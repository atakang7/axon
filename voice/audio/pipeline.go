package audio

import (
	"context"
	"crypto/sha256"
	"sync"
)

// PipelineConfig configures SentenceTTSPipeline.
type PipelineConfig struct {
	SampleRate int           // default 44100 Hz
	PlayLead   int           // PCM bytes buffered before opening player (default ~150 ms)
	Prefetch   int           // concurrent TTS clause synthesis workers ahead of playback (default 2)
	CacheSize  int           // LRU cached clause PCM entries (default 64)
	CacheSalt  string        // model + voice ID salt for cache keys
	Synth      Synthesizer   // required TTS synthesizer
	NewPlayer  PlayerFactory // required PCM player constructor
}

// SentenceTTSPipeline turns a streaming LLM response (or full line) into
// gapless audio by splitting text into spoken clauses, prefetching clause N+1
// via TTS while clause N plays, and draining all clauses into one PCMPlayer.
type SentenceTTSPipeline struct {
	cfg PipelineConfig

	cacheMu sync.Mutex
	cache   map[[32]byte][]byte
	order   [][32]byte
}

// NewSentenceTTSPipeline builds a concurrent clause-streaming TTS pipeline.
func NewSentenceTTSPipeline(cfg PipelineConfig) *SentenceTTSPipeline {
	if cfg.SampleRate <= 0 {
		cfg.SampleRate = 44100
	}
	if cfg.PlayLead <= 0 {
		cfg.PlayLead = cfg.SampleRate * 2 * 150 / 1000
	}
	if cfg.Prefetch <= 0 {
		cfg.Prefetch = 2
	}
	if cfg.CacheSize <= 0 {
		cfg.CacheSize = 64
	}
	return &SentenceTTSPipeline{
		cfg:   cfg,
		cache: make(map[[32]byte][]byte, cfg.CacheSize),
	}
}

type clauseJob struct {
	clause string
	ready  chan struct{} // closed once synthesis completes (or streams)
	mu     sync.Mutex
	chunks [][]byte
	done   bool
	err    error
	wake   chan struct{}
}

func newClauseJob(clause string) *clauseJob {
	return &clauseJob{
		clause: clause,
		ready:  make(chan struct{}),
		wake:   make(chan struct{}, 1),
	}
}

func (j *clauseJob) appendPCM(b []byte) {
	if len(b) == 0 {
		return
	}
	cp := append([]byte(nil), b...)
	j.mu.Lock()
	j.chunks = append(j.chunks, cp)
	j.mu.Unlock()
	select {
	case j.wake <- struct{}{}:
	default:
	}
}

func (j *clauseJob) finish(err error) {
	j.mu.Lock()
	j.done = true
	j.err = err
	j.mu.Unlock()
	close(j.ready)
	select {
	case j.wake <- struct{}{}:
	default:
	}
}

// StreamSession accepts live LLM tokens for one spoken turn and drains synthesized
// PCM clauses in strict order into a single gapless PCMPlayer.
type StreamSession struct {
	p        *SentenceTTSPipeline
	ctx      context.Context
	cancel   context.CancelFunc
	splitter *ClauseSplitter
	jobs     chan *clauseJob
	sem      chan struct{}
	onStart  func(PCMPlayer)

	finishOnce sync.Once
	doneCh     chan struct{}
	mu         sync.Mutex
	allPCM     []byte
	err        error
	player     PCMPlayer
}

// StartStream opens a new live token-to-speech streaming session.
// onPlayerStart is invoked once as soon as PlayLead PCM bytes arrive.
func (p *SentenceTTSPipeline) StartStream(ctx context.Context, onPlayerStart func(PCMPlayer)) *StreamSession {
	sctx, cancel := context.WithCancel(ctx)
	s := &StreamSession{
		p:        p,
		ctx:      sctx,
		cancel:   cancel,
		splitter: NewClauseSplitter(),
		jobs:     make(chan *clauseJob, 32),
		sem:      make(chan struct{}, p.cfg.Prefetch),
		onStart:  onPlayerStart,
		doneCh:   make(chan struct{}),
	}
	go s.drainLoop()
	return s
}

// PushToken feeds a streamed text token (or full text) into the clause splitter,
// launching background TTS synthesis immediately whenever a clause completes.
func (s *StreamSession) PushToken(tok string) {
	if s.ctx.Err() != nil || tok == "" {
		return
	}
	for _, clause := range s.splitter.Push(tok) {
		s.enqueueClause(clause)
	}
}

// CloseInput flushes the final trailing clause and waits for all audio synthesis
// (and player End() handoff) to complete. Returns total synthesized PCM and any error.
func (s *StreamSession) CloseInput() ([]byte, error) {
	s.finishOnce.Do(func() {
		if tail := s.splitter.Flush(); tail != "" && s.ctx.Err() == nil {
			s.enqueueClause(tail)
		}
		close(s.jobs)
	})
	<-s.doneCh
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.allPCM, s.err
}

// Abort immediately cancels in-flight TTS synthesis and stops the active player (<10ms barge-in).
func (s *StreamSession) Abort() {
	s.cancel()
	s.finishOnce.Do(func() {
		close(s.jobs)
	})
	s.mu.Lock()
	pl := s.player
	s.mu.Unlock()
	if pl != nil {
		pl.Stop()
	}
}

func (s *StreamSession) enqueueClause(clause string) {
	job := newClauseJob(clause)
	select {
	case s.jobs <- job:
	case <-s.ctx.Done():
		return
	}
	go func() {
		select {
		case s.sem <- struct{}{}:
			defer func() { <-s.sem }()
		case <-s.ctx.Done():
			job.finish(s.ctx.Err())
			return
		}
		key := s.p.cacheKey(clause)
		if cached := s.p.getCached(key); cached != nil {
			job.appendPCM(cached)
			job.finish(nil)
			return
		}
		var full []byte
		err := s.p.cfg.Synth(s.ctx, clause, func(pcm []byte) {
			// Ensure 16-bit sample alignment.
			even := len(pcm) &^ 1
			if even > 0 {
				chunk := pcm[:even]
				full = append(full, chunk...)
				job.appendPCM(chunk)
			}
		})
		if err == nil && len(full) > 0 {
			s.p.putCached(key, full)
		}
		job.finish(err)
	}()
}

func (s *StreamSession) drainLoop() {
	defer close(s.doneCh)
	var leadBuf []byte
	var pl PCMPlayer
	var firstErr error

	ensureStarted := func(force bool) bool {
		if pl != nil {
			return true
		}
		if !force && len(leadBuf) < s.p.cfg.PlayLead {
			return false
		}
		if len(leadBuf) == 0 {
			return false
		}
		newPl, err := s.p.cfg.NewPlayer(s.p.cfg.SampleRate)
		if err != nil {
			firstErr = err
			s.cancel()
			return false
		}
		pl = newPl
		s.mu.Lock()
		s.player = pl
		s.mu.Unlock()
		pl.Write(leadBuf)
		leadBuf = nil
		if s.onStart != nil {
			s.onStart(pl)
		}
		return true
	}

	for job := range s.jobs {
		readIdx := 0
		for {
			job.mu.Lock()
			var batch [][]byte
			if readIdx < len(job.chunks) {
				batch = append(batch, job.chunks[readIdx:]...)
				readIdx = len(job.chunks)
			}
			done := job.done
			jerr := job.err
			job.mu.Unlock()

			for _, chunk := range batch {
				s.mu.Lock()
				s.allPCM = append(s.allPCM, chunk...)
				s.mu.Unlock()
				if pl != nil {
					pl.Write(chunk)
				} else {
					leadBuf = append(leadBuf, chunk...)
					ensureStarted(false)
				}
			}
			if done {
				if jerr != nil && firstErr == nil {
					firstErr = jerr
					s.cancel()
				}
				break
			}
			select {
			case <-job.wake:
			case <-s.ctx.Done():
				if firstErr == nil {
					firstErr = s.ctx.Err()
				}
				break
			}
			if s.ctx.Err() != nil && firstErr != nil {
				break
			}
		}
		if firstErr != nil {
			break
		}
	}

	if firstErr == nil && pl == nil && len(leadBuf) > 0 {
		ensureStarted(true)
	}
	if pl != nil {
		if firstErr != nil {
			pl.Stop()
		} else {
			pl.End()
		}
	}
	s.mu.Lock()
	s.err = firstErr
	s.mu.Unlock()
}

// SpeakText is a convenience wrapper that speaks a complete string through the
// same sentence-pipelined engine.
func (p *SentenceTTSPipeline) SpeakText(ctx context.Context, text string, onPlayerStart func(PCMPlayer)) ([]byte, error) {
	sess := p.StartStream(ctx, onPlayerStart)
	sess.PushToken(text)
	return sess.CloseInput()
}

func (p *SentenceTTSPipeline) cacheKey(clause string) [32]byte {
	return sha256.Sum256([]byte(p.cfg.CacheSalt + "\x00pcm\x00" + clause))
}

func (p *SentenceTTSPipeline) getCached(k [32]byte) []byte {
	p.cacheMu.Lock()
	defer p.cacheMu.Unlock()
	b, ok := p.cache[k]
	if !ok {
		return nil
	}
	return append([]byte(nil), b...)
}

func (p *SentenceTTSPipeline) putCached(k [32]byte, pcm []byte) {
	p.cacheMu.Lock()
	defer p.cacheMu.Unlock()
	if _, ok := p.cache[k]; ok {
		return
	}
	p.cache[k] = append([]byte(nil), pcm...)
	p.order = append(p.order, k)
	if len(p.order) > p.cfg.CacheSize {
		delete(p.cache, p.order[0])
		p.order = p.order[1:]
	}
}
