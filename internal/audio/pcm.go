package audio

import (
	"bytes"
	"encoding/binary"
	"math"
	"sort"
)

// WAVBytes wraps raw 16-bit little-endian mono PCM in a standard RIFF/WAVE header.
func WAVBytes(pcm []byte, sampleRate int) []byte {
	var b bytes.Buffer
	b.Grow(44 + len(pcm))
	w := func(v any) { _ = binary.Write(&b, binary.LittleEndian, v) }
	b.WriteString("RIFF")
	w(uint32(36 + len(pcm)))
	b.WriteString("WAVEfmt ")
	w(uint32(16))
	w(uint16(1))
	w(uint16(1))
	w(uint32(sampleRate))
	w(uint32(sampleRate * 2))
	w(uint16(2))
	w(uint16(16))
	b.WriteString("data")
	w(uint32(len(pcm)))
	b.Write(pcm)
	return b.Bytes()
}

// Voiced reports whether 16-bit mono PCM at sampleRate contains at least 120 ms
// (6 x 20 ms frames) clearly above the clip's own noise floor.
func Voiced(pcm []byte, sampleRate int) bool {
	if sampleRate <= 0 {
		sampleRate = 16000
	}
	lv := FrameLevels(pcm, sampleRate)
	if len(lv) < 6 {
		return false
	}
	floor := QuantileLoudness(lv, 0.2)
	th := math.Min(0.01, math.Max(0.002, floor*3))
	loud := 0
	for _, v := range lv {
		if v > th {
			if loud++; loud >= 6 {
				return true
			}
		}
	}
	return false
}

// FrameLevels computes normalized [0..1] RMS loudness per 20 ms frame.
func FrameLevels(pcm []byte, sampleRate int) []float64 {
	frame := sampleRate * 2 / 50
	if frame <= 0 {
		return nil
	}
	var lv []float64
	for i := 0; i+frame <= len(pcm); i += frame {
		lv = append(lv, RMS(pcm[i:i+frame]))
	}
	return lv
}

// QuantileLoudness returns the q-quantile [0..1] of a slice of frame levels.
func QuantileLoudness(levels []float64, q float64) float64 {
	if len(levels) == 0 {
		return 0
	}
	cp := append([]float64(nil), levels...)
	sort.Float64s(cp)
	idx := int(q * float64(len(cp)-1))
	if idx < 0 {
		idx = 0
	}
	if idx >= len(cp) {
		idx = len(cp) - 1
	}
	return cp[idx]
}

// NormalizeGain lifts a quiet 16-bit PCM clip toward half-scale (16384), capped
// at 16x amplification so pure silence is never blown up into hiss.
func NormalizeGain(pcm []byte) []byte {
	peak := 0
	for i := 0; i+1 < len(pcm); i += 2 {
		v := int(int16(uint16(pcm[i]) | uint16(pcm[i+1])<<8))
		if v < 0 {
			v = -v
		}
		if v > peak {
			peak = v
		}
	}
	if peak == 0 || peak >= 16384 {
		return pcm
	}
	g := math.Min(16, 16384/float64(peak))
	out := make([]byte, len(pcm))
	for i := 0; i+1 < len(pcm); i += 2 {
		v := int16(float64(int16(uint16(pcm[i])|uint16(pcm[i+1])<<8)) * g)
		out[i], out[i+1] = byte(v), byte(uint16(v)>>8)
	}
	return out
}

// RMS returns normalized [0..1] root-mean-square amplitude of 16-bit mono PCM.
func RMS(b []byte) float64 {
	var sum float64
	n := len(b) / 2
	if n == 0 {
		return 0
	}
	for i := 0; i+1 < len(b); i += 2 {
		v := float64(int16(uint16(b[i])|uint16(b[i+1])<<8)) / 32768
		sum += v * v
	}
	return math.Sqrt(sum / float64(n))
}
