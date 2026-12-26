// Package telegram lets Axon reach the user's phone over Telegram, through a
// bot of their own. Nothing else in Axon knows Telegram.
package telegram

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/atakang7/axon/v2/internal/phone"
)

// Kind is Telegram as a place to be reached at. Base is another Bot API
// server, or "" for Telegram's own.
func Kind(base string) phone.Kind {
	return phone.Kind{
		Name: "Telegram",
		New:  "https://t.me/BotFather?text=%2Fnewbot",
		Make: "Send the message that is ready there, and answer its two questions with any name; the second has to end in bot.",
		Find: "In Telegram, open @BotFather, send /newbot and pick any name; the second has to end in bot.",
		Key:  regexp.MustCompile(`\b\d{6,12}:[A-Za-z0-9_-]{30,50}`),
		Like: "123456789:AbC…",
		Last: "press Start",
		Open: func(key, address string) phone.Chat {
			id, _ := strconv.ParseInt(address, 10, 64)
			return chat{bot: bot{key, base}, id: id}
		},
		Join: bot{base: base}.join,
	}
}

// bot is the small part of Telegram's Bot API that Axon uses.
type bot struct{ token, base string }

// chat is a bot's private chat with the user.
type chat struct {
	bot
	id     int64
	hushed bool
}

var (
	albumWait   = time.Second            // how far apart the pictures of an album can arrive
	forwardWait = 400 * time.Millisecond // how long after its words something forwarded can arrive
	pause       = 3 * time.Second        // after a failed call
)

func (chat) Limits() phone.Limits { return phone.Limits{Name: "Telegram", Takes: 20, Gives: 50} }

// Next leaves out what others wrote: a stranger who finds the bot gets
// nothing, not even an answer.
func (c chat) Next(ctx context.Context, after int64, wait time.Duration) ([]phone.Event, error) {
	ups, err := c.poll(ctx, after, wait)
	for err == nil && len(ups) > 0 {
		soon := c.more(ups[len(ups)-1])
		if soon == 0 || !sleep(ctx, soon) {
			break
		}
		more, err := c.poll(ctx, after, 0)
		if err != nil || len(more) <= len(ups) {
			break
		}
		ups = more
	}
	var out []phone.Event
	var last *message
	for _, u := range ups {
		e, m := c.event(u), u.Message
		if e.ID == "" || m == nil {
			out, last = append(out, e), nil
			continue
		}
		from := ""
		if m.Forward != nil && (e.Text != "" || e.Voice != "" || len(e.Files) > 0) {
			from = "The user forwarded this from " + m.Forward.name() + ":\n"
		}
		if last == nil || !together(last, m) || e.Voice != "" && out[len(out)-1].Voice != "" {
			e.Text = from + e.Text
			out, last = append(out, e), m
			continue
		}
		was := &out[len(out)-1] // one wish
		if last.Forward != nil && m.Forward != nil && last.Forward.name() == m.Forward.name() {
			from = ""
		}
		was.Mark, was.Files, was.Voice = e.Mark, append(was.Files, e.Files...), was.Voice+e.Voice
		was.Text = strings.TrimSpace(was.Text + "\n" + from + e.Text)
		last = m
	}
	return out, err
}

// more is how long to wait for what may belong to a message. Telegram sends
// each picture of an album by itself, the words written while forwarding before
// what is forwarded, and a long text in pieces.
func (c chat) more(u update) time.Duration {
	m := u.Message
	switch {
	case m == nil || m.Chat.ID != c.id || m.Forward == nil && phone.IsStop(m.Text):
		return 0
	case m.Album != "" || m.Forward != nil || m.long():
		return albumWait
	case m.Text != "":
		return forwardWait
	}
	return 0
}

// together is whether two messages in a row were sent as one.
func together(a, b *message) bool {
	if a.Album != "" && a.Album == b.Album {
		return true
	}
	if b.Date-a.Date > 1 { // in seconds: nobody writes the next one that fast
		return false
	}
	return b.Forward != nil && (a.Forward != nil || a.Text != "") ||
		a.long() && a.Forward == nil && b.Text != "" && b.ReplyTo == nil
}

// long is whether a text may have been cut for being too long.
func (m *message) long() bool { return len(utf16.Encode([]rune(m.Text))) > mostText-100 }

// origin is who wrote what the user forwards.
type origin struct {
	User struct {
		First string `json:"first_name"`
		Last  string `json:"last_name"`
	} `json:"sender_user"`
	Hidden string `json:"sender_user_name"`
	Group  struct {
		Title string `json:"title"`
	} `json:"sender_chat"`
	Channel struct {
		Title string `json:"title"`
	} `json:"chat"`
}

func (o *origin) name() string {
	name := strings.TrimSpace(o.User.First + " " + o.User.Last)
	return cmp.Or(name, o.Hidden, o.Group.Title, o.Channel.Title, "someone")
}

func (c chat) event(u update) phone.Event {
	e := phone.Event{Mark: u.ID}
	if r := u.Reaction; r != nil && r.Chat.ID == c.id && len(r.New) > 0 {
		switch r.New[len(r.New)-1].Emoji {
		case "👍", "❤", "🔥", "👏", "🎉", "👌", "💯", "🤩":
			e.Feel = 1
		case "👎", "💩", "🤮", "😢", "🤬":
			e.Feel = -1
		default:
			return e
		}
		e.ID = strconv.FormatInt(r.MessageID, 10)
	}
	m := u.Message
	if m == nil && u.Edited != nil && u.Edited.Text+u.Edited.Caption != "" { // without words it is a place on the move
		m = u.Edited
	}
	if m == nil || m.Chat.ID != c.id || strings.HasPrefix(m.Text, "/start") {
		return e
	}
	e.ID, e.Text = strconv.FormatInt(m.ID, 10), m.words()
	e.Edited = m == u.Edited
	if m.ReplyTo != nil {
		e.ReplyTo, e.Was = strconv.FormatInt(m.ReplyTo.ID, 10), m.ReplyTo.words()
		e.WasFiles, e.Quote = m.ReplyTo.files(), m.Quote.Text
		if m.ReplyTo.Voice != nil {
			e.WasVoice = m.ReplyTo.Voice.ID
		}
	}
	if m.Voice != nil {
		e.Voice = m.Voice.ID
	}
	e.Files = m.files()
	return e
}

func (m *message) files() (out []phone.File) {
	if n := len(m.Photo); n > 0 {
		out = append(out, phone.File{Ref: m.Photo[n-1].ID})
	}
	for _, f := range []*fileRef{m.File, m.Audio, m.Video, m.Note} {
		if f != nil {
			out = append(out, phone.File{Ref: f.ID, Name: f.Name})
		}
	}
	return out
}

// words is what the message says, with the addresses hidden behind its words.
func (m *message) words() string {
	said, marks := utf16.Encode([]rune(m.Text+m.Caption)), slices.Concat(m.Marks, m.CaptionMarks)
	for _, l := range slices.Backward(marks) { // from the end: the places stay right
		if end := l.At + l.Len; l.URL != "" && l.At >= 0 && l.Len >= 0 && end <= len(said) {
			said = slices.Insert(said, end, utf16.Encode([]rune(" ("+l.URL+")"))...)
		}
	}
	return string(utf16.Decode(said))
}

// mark is something about a part of the words. URL is set for a hidden link.
type mark struct {
	At  int    `json:"offset"`
	Len int    `json:"length"`
	URL string `json:"url"`
}

// join waits for the first who presses Start behind a link nobody can guess.
func (b bot) join(ctx context.Context, key string, show func(string) error) (string, int64, error) {
	b.token = key
	var me struct {
		Username string `json:"username"`
	}
	if err := b.call(ctx, "getMe", map[string]any{}, &me); err != nil {
		return "", 0, err
	}
	secret := make([]byte, 16)
	if _, err := rand.Read(secret); err != nil {
		return "", 0, err
	}
	code := hex.EncodeToString(secret)
	if err := show("https://t.me/" + me.Username + "?start=" + code); err != nil {
		return "", 0, err
	}
	after := int64(0)
	for ctx.Err() == nil {
		ups, err := b.poll(ctx, after, 50*time.Second)
		var no *apiError
		if errors.As(err, &no) && no.Is(phone.ErrRefused) && no.Code != http.StatusConflict { // that is the daemon, about to stop listening
			return "", 0, err
		}
		if err != nil {
			sleep(ctx, pause)
			continue
		}
		for _, u := range ups {
			after = u.ID
			if m := u.Message; m != nil && m.Chat.Type == "private" && m.Text == "/start "+code {
				return strconv.FormatInt(m.Chat.ID, 10), after, nil
			}
		}
	}
	return "", 0, ctx.Err()
}

type update struct {
	ID       int64     `json:"update_id"`
	Message  *message  `json:"message"`
	Edited   *message  `json:"edited_message"`
	Reaction *reaction `json:"message_reaction"`
}

type message struct {
	ID   int64 `json:"message_id"`
	Chat struct {
		ID   int64  `json:"id"`
		Type string `json:"type"`
	} `json:"chat"`
	Text    string   `json:"text"`
	Caption string   `json:"caption"`
	ReplyTo *message `json:"reply_to_message"`
	Quote   struct {
		Text string `json:"text"`
	} `json:"quote"` // the part of it they picked
	Marks        []mark    `json:"entities"`
	CaptionMarks []mark    `json:"caption_entities"`
	Voice        *fileRef  `json:"voice"`
	Photo        []fileRef `json:"photo"` // the same picture, smallest first
	File         *fileRef  `json:"document"`
	Audio        *fileRef  `json:"audio"`
	Video        *fileRef  `json:"video"`
	Note         *fileRef  `json:"video_note"`
	Date         int64     `json:"date"`
	Forward      *origin   `json:"forward_origin"`
	Album        string    `json:"media_group_id"` // sent together: one message each
}

type fileRef struct {
	ID   string `json:"file_id"`
	Name string `json:"file_name"`
}

type reaction struct {
	Chat struct {
		ID int64 `json:"id"`
	} `json:"chat"`
	MessageID int64 `json:"message_id"`
	New       []struct {
		Emoji string `json:"emoji"`
	} `json:"new_reaction"`
}

// poll waits for what the user does next, for up to wait.
func (b bot) poll(ctx context.Context, after int64, wait time.Duration) ([]update, error) {
	ctx, cancel := context.WithTimeout(ctx, wait+15*time.Second)
	defer cancel()
	var out []update
	err := b.call(ctx, "getUpdates", map[string]any{
		"offset": after + 1, "timeout": int(wait.Seconds()), "allowed_updates": []string{"message", "edited_message", "message_reaction"},
	}, &out)
	return out, err
}

// Say goes on in another message where one is full.
func (c chat) Say(ctx context.Context, text, replyTo string, ask bool) (string, error) {
	now, rest := split(text, mostText)
	in := map[string]any{"chat_id": c.id, "text": now, "link_preview_options": map[string]any{"is_disabled": true}}
	if to, err := strconv.ParseInt(replyTo, 10, 64); err == nil {
		in["reply_parameters"] = map[string]any{"message_id": to, "allow_sending_without_reply": true}
	}
	if c.hushed {
		in["disable_notification"] = true
	}
	if ask && rest == "" {
		in["reply_markup"] = map[string]any{"force_reply": true}
	}
	var m message
	if err := c.call(ctx, "sendMessage", in, &m); err != nil {
		return "", err
	}
	return c.goOn(ctx, strconv.FormatInt(m.ID, 10), rest, ask)
}

func (c chat) Show(ctx context.Context, picture []byte, caption string) (string, error) {
	now, rest := split(caption, mostCaption)
	id, err := c.upload(ctx, "sendPhoto", "photo", "result.png", picture, now)
	if err != nil {
		return "", err
	}
	return c.goOn(ctx, id, rest, false)
}

// goOn says the rest of what is already half said. It keeps trying by itself:
// an error would make the caller say the first half again.
func (c chat) goOn(ctx context.Context, id, rest string, ask bool) (string, error) {
	for rest != "" {
		next, err := c.Hushed().Say(ctx, rest, "", ask)
		if err == nil {
			return next, nil
		}
		if errors.Is(err, phone.ErrRefused) || !sleep(ctx, pause) {
			return id, err
		}
	}
	return id, nil
}

func (c chat) Give(ctx context.Context, name string, data []byte) (string, error) {
	return c.upload(ctx, "sendDocument", "document", name, data, "")
}

func (c chat) upload(ctx context.Context, method, field, name string, data []byte, caption string) (string, error) {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	mw.WriteField("chat_id", strconv.FormatInt(c.id, 10))
	if c.hushed {
		mw.WriteField("disable_notification", "true")
	}
	if caption != "" {
		mw.WriteField("caption", caption)
	}
	f, _ := mw.CreateFormFile(field, name)
	f.Write(data)
	mw.Close()
	var m message
	err := c.post(ctx, method, mw.FormDataContentType(), &body, &m)
	return strconv.FormatInt(m.ID, 10), err
}

func (c chat) Nod(ctx context.Context, msg string) error {
	id, err := strconv.ParseInt(msg, 10, 64)
	if err != nil {
		return err
	}
	return c.call(ctx, "setMessageReaction", map[string]any{
		"chat_id": c.id, "message_id": id, "reaction": []map[string]string{{"type": "emoji", "emoji": "👌"}},
	}, nil)
}

func (c chat) Hushed() phone.Chat {
	c.hushed = true
	return c
}

func (c chat) Typing(ctx context.Context) {
	_ = c.call(ctx, "sendChatAction", map[string]any{"chat_id": c.id, "action": "typing"}, nil)
}

func (b bot) Fetch(ctx context.Context, id string) ([]byte, error) {
	var f struct {
		Path string `json:"file_path"`
	}
	if err := b.call(ctx, "getFile", map[string]any{"file_id": id}, &f); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.server()+"/file/bot"+b.token+"/"+f.Path, nil)
	if err != nil {
		return nil, b.hide(err)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, b.hide(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("telegram: file download: %s", res.Status)
	}
	return io.ReadAll(io.LimitReader(res.Body, 20<<20)) // Telegram's own limit
}

func (b bot) server() string {
	if b.base != "" {
		return b.base
	}
	return "https://api.telegram.org"
}

func (b bot) call(ctx context.Context, method string, in, out any) error {
	data, err := json.Marshal(in)
	if err != nil {
		return err
	}
	return b.post(ctx, method, "application/json", bytes.NewReader(data), out)
}

func (b bot) post(ctx context.Context, method, kind string, body io.Reader, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.server()+"/bot"+b.token+"/"+method, body)
	if err != nil {
		return b.hide(err)
	}
	req.Header.Set("Content-Type", kind)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return b.hide(err)
	}
	defer res.Body.Close()
	var got struct {
		OK          bool            `json:"ok"`
		Code        int             `json:"error_code"`
		Description string          `json:"description"`
		Result      json.RawMessage `json:"result"`
	}
	if err := json.NewDecoder(res.Body).Decode(&got); err != nil {
		return fmt.Errorf("telegram: %s: %s", method, res.Status)
	}
	if !got.OK {
		return &apiError{Code: got.Code, Text: got.Description}
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(got.Result, out)
}

// hide keeps the token, which is part of every address, out of errors.
func (b bot) hide(err error) error {
	if b.token == "" {
		return err
	}
	return errors.New(strings.ReplaceAll(err.Error(), b.token, "<token>"))
}

type apiError struct {
	Code int
	Text string
}

func (e *apiError) Error() string { return "telegram: " + e.Text }

func (e *apiError) Is(target error) bool {
	if target == phone.ErrShut { // blocked, or the key was taken back
		return e.Code == http.StatusForbidden || e.Code == http.StatusUnauthorized
	}
	return target == phone.ErrRefused && e.Code >= 400 && e.Code < 500 && e.Code != http.StatusTooManyRequests
}

func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// Telegram's limits, in its own count: an emoji is two or more.
const mostText, mostCaption = 4096, 1024

// split cuts off what fits, after a line or a word where it can.
func split(s string, most int) (now, rest string) {
	n, end, word, line := 0, len(s), 0, 0
	for i, r := range s {
		if n += max(1, utf16.RuneLen(r)); n > most {
			end = i
			break
		}
		if r == '\n' {
			line = i
		} else if r == ' ' {
			word = i
		}
	}
	if end == len(s) {
		return s, ""
	}
	if line > end/2 {
		end = line
	} else if word > end/2 {
		end = word
	}
	return s[:end], strings.TrimSpace(s[end:])
}
