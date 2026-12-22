package phone

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Bot is the small part of Telegram's Bot API the phone plugin uses.
type Bot struct {
	Token string
	Base  string // default https://api.telegram.org
}

type update struct {
	ID       int64     `json:"update_id"`
	Message  *message  `json:"message"`
	Reaction *reaction `json:"message_reaction"`
}

type message struct {
	ID   int64 `json:"message_id"`
	Chat struct {
		ID   int64  `json:"id"`
		Type string `json:"type"`
	} `json:"chat"`
	Text    string    `json:"text"`
	Caption string    `json:"caption"`
	ReplyTo *message  `json:"reply_to_message"`
	Voice   *fileRef  `json:"voice"`
	Photo   []fileRef `json:"photo"` // the same picture, smallest first
	File    *fileRef  `json:"document"`
	Audio   *fileRef  `json:"audio"`
	Video   *fileRef  `json:"video"`
	Note    *fileRef  `json:"video_note"`
	Album   string    `json:"media_group_id"` // sent together: one message each

	rest []*message // the others of its album
}

// attached is everything the user sent with the words, but not a voice note.
func (m *message) attached() (out []fileRef) {
	if n := len(m.Photo); n > 0 {
		out = append(out, m.Photo[n-1])
	}
	for _, f := range []*fileRef{m.File, m.Audio, m.Video, m.Note} {
		if f != nil {
			out = append(out, *f)
		}
	}
	for _, r := range m.rest {
		out = append(out, r.attached()...)
	}
	return out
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
func (b Bot) poll(ctx context.Context, after int64, wait time.Duration) ([]update, error) {
	ctx, cancel := context.WithTimeout(ctx, wait+15*time.Second)
	defer cancel()
	var out []update
	err := b.call(ctx, "getUpdates", map[string]any{
		"offset": after + 1, "timeout": int(wait.Seconds()), "allowed_updates": []string{"message", "message_reaction"},
	}, &out)
	return out, err
}

// send writes to the chat and returns the message's ID.
func (b Bot) send(ctx context.Context, chat int64, text string, replyTo int64, ask bool) (int64, error) {
	in := map[string]any{"chat_id": chat, "text": clip(text, 4096), "link_preview_options": map[string]any{"is_disabled": true}}
	if replyTo != 0 {
		in["reply_parameters"] = map[string]any{"message_id": replyTo, "allow_sending_without_reply": true}
	}
	if ask {
		in["reply_markup"] = map[string]any{"force_reply": true}
	}
	var m message
	err := b.call(ctx, "sendMessage", in, &m)
	return m.ID, err
}

func (b Bot) sendPhoto(ctx context.Context, chat int64, png []byte, caption string) (int64, error) {
	return b.upload(ctx, chat, "sendPhoto", "photo", "result.png", png, caption)
}

func (b Bot) sendFile(ctx context.Context, chat int64, name string, data []byte) (int64, error) {
	return b.upload(ctx, chat, "sendDocument", "document", name, data, "")
}

func (b Bot) upload(ctx context.Context, chat int64, method, field, name string, data []byte, caption string) (int64, error) {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	mw.WriteField("chat_id", strconv.FormatInt(chat, 10))
	if caption != "" {
		mw.WriteField("caption", clip(caption, 1024))
	}
	f, _ := mw.CreateFormFile(field, name)
	f.Write(data)
	mw.Close()
	var m message
	err := b.post(ctx, method, mw.FormDataContentType(), &body, &m)
	return m.ID, err
}

// react answers a message without adding a line to the chat.
func (b Bot) react(ctx context.Context, chat, msg int64, emoji string) error {
	return b.call(ctx, "setMessageReaction", map[string]any{
		"chat_id": chat, "message_id": msg, "reaction": []map[string]string{{"type": "emoji", "emoji": emoji}},
	}, nil)
}

// typing shows that an answer is coming until ctx ends. Telegram shows it for
// five seconds each time.
func (b Bot) typing(ctx context.Context, chat int64) {
	show := func() {
		_ = b.call(ctx, "sendChatAction", map[string]any{"chat_id": chat, "action": "typing"}, nil)
	}
	show()
	every := typingEvery
	go func() {
		for sleep(ctx, every); ctx.Err() == nil; sleep(ctx, every) {
			show()
		}
	}()
}

func (b Bot) name(ctx context.Context) (string, error) {
	var me struct {
		Username string `json:"username"`
	}
	err := b.call(ctx, "getMe", map[string]any{}, &me)
	return me.Username, err
}

func (b Bot) download(ctx context.Context, id string) ([]byte, error) {
	var f struct {
		Path string `json:"file_path"`
	}
	if err := b.call(ctx, "getFile", map[string]any{"file_id": id}, &f); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.base()+"/file/bot"+b.Token+"/"+f.Path, nil)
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

func (b Bot) base() string {
	if b.Base != "" {
		return b.Base
	}
	return "https://api.telegram.org"
}

func (b Bot) call(ctx context.Context, method string, in, out any) error {
	data, err := json.Marshal(in)
	if err != nil {
		return err
	}
	return b.post(ctx, method, "application/json", bytes.NewReader(data), out)
}

func (b Bot) post(ctx context.Context, method, kind string, body io.Reader, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.base()+"/bot"+b.Token+"/"+method, body)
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
func (b Bot) hide(err error) error {
	if b.Token == "" {
		return err
	}
	return errors.New(strings.ReplaceAll(err.Error(), b.Token, "<token>"))
}

type apiError struct {
	Code int
	Text string
}

func (e *apiError) Error() string { return "telegram: " + e.Text }

// refused means that trying the same again cannot work.
func refused(err error) bool {
	var e *apiError
	return errors.As(err, &e) && e.Code >= 400 && e.Code < 500 && e.Code != http.StatusTooManyRequests
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}
