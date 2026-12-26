package phone

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"time"
)

// Chat is one conversation with the user, wherever it takes place. Everything
// Axon does on a phone goes through it, so a new place to be reached is a new
// Chat and nothing else.
type Chat interface {
	// Next is what the user did after a mark, and waits for it for a while.
	// Asked again with the same mark, it gives the same again.
	Next(ctx context.Context, after int64, wait time.Duration) ([]Event, error)
	// Say, Show and Give send words, a picture and a file, and return the
	// message's ID. With ask, the user's answer is meant as a reply to it.
	Say(ctx context.Context, text, replyTo string, ask bool) (string, error)
	Show(ctx context.Context, picture []byte, caption string) (string, error)
	Give(ctx context.Context, name string, data []byte) (string, error)
	// Nod shows that a message was understood, without adding a line.
	Nod(ctx context.Context, msg string) error
	// Hushed is the same chat, where what is sent arrives without a sound.
	Hushed() Chat
	// Typing shows for a few seconds that an answer is coming.
	Typing(ctx context.Context)
	// Fetch loads a voice note or a file the user sent.
	Fetch(ctx context.Context, ref string) ([]byte, error)
	Limits() Limits
}

// Limits are what a place can carry, for telling the user why something
// didn't come through.
type Limits struct {
	Name         string
	Takes, Gives int64 // the largest file from the user and to them, in MB
}

// Event is one thing the user did. Without an ID it only moves the mark.
type Event struct {
	Mark     int64  // counts up, and is the same on each of the user's machines
	ID       string // the message, or the one a feeling is about
	Text     string
	ReplyTo  string // the message it answers, and what that said
	Was      string
	Quote    string // the part of it they picked
	WasVoice string
	WasFiles []File
	Voice    string
	Files    []File
	Edited   bool // a message they had sent before now says this
	Feel     int  // above zero they liked the message, below zero not
}

// File is something the user sent, to be fetched by its Ref.
type File struct{ Ref, Name string }

// ErrRefused marks an error after which trying the same again cannot work.
var ErrRefused = errors.New("refused")

// ErrShut marks a refusal that is not about the words: nothing gets through
// until the user opens the chat again.
var ErrShut = errors.New("the chat is shut")

// Kind is a sort of place a phone can be reached at, and the words for
// connecting one.
type Kind struct {
	Name string
	New  string         // the page where the user makes their own end of it
	Make string         // what to do there once it is open
	Find string         // the same, for when it can't be opened for them
	Key  *regexp.Regexp // what they copy there
	Like string         // what such a key looks like
	Last string         // the last thing to do, as in "press Start"
	Open func(key, address string) Chat
	// Join shows a link and waits for the first who opens it.
	Join func(ctx context.Context, key string, show func(link string) error) (address string, after int64, err error)
}

// open is the chat of a pairing, or nil if there is none or this machine
// doesn't know its kind.
// The first kind also has the pairings from before kinds had names.
func (p *Phone) open(pair Pairing) Chat {
	if pair.Chat == "" {
		return nil
	}
	for i, k := range p.Kinds {
		if k.Name == pair.Kind || (pair.Kind == "" && i == 0) {
			return k.Open(pair.Token, string(pair.Chat))
		}
	}
	return nil
}

// Address is where in its kind the user is. Older versions of Axon kept one
// that is a number as a number.
type Address string

func (a *Address) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		return json.Unmarshal(b, (*string)(a))
	}
	var n int64
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}
	if *a = ""; n != 0 {
		*a = Address(strconv.FormatInt(n, 10))
	}
	return nil
}
