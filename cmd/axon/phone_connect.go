package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/internal/daemon"
	"github.com/atakang7/axon/v2/internal/desk"
	"github.com/atakang7/axon/v2/internal/phone"
	"github.com/atakang7/axon/v2/plug/telegram"
)

// Connecting a phone takes a key only the user can make. Axon opens the right
// place and picks up the rest: nothing is typed, and no terminal is needed.

// phoneKinds are the places a phone can be reached at. The first is the one
// "message me on my phone" connects.
func phoneKinds() []phone.Kind { return []phone.Kind{telegram.Kind(telegramURL())} }

var (
	clipboardEvery = 500 * time.Millisecond
	connectLimit   = 15 * time.Minute
)

// askForKey opens the page where the key is made and says what to do there.
func askForKey(d desk.DesktopController, k phone.Kind) string {
	if d != nil && d.OpenTarget(k.New) == nil {
		return k.Name + " is opening. " + k.Make
	}
	return k.Find
}

// takeKey waits until the user has copied the key, or typed it. It does not
// stay on the clipboard.
func takeKey(ctx context.Context, d desk.DesktopController, k phone.Kind, typed <-chan string) (string, error) {
	for {
		if d != nil {
			if text, err := d.GetClipboard(); err == nil {
				if key := k.Key.FindString(text); key != "" {
					_ = d.SetClipboard("")
					return key, nil
				}
			}
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case key := <-typed:
			if key = k.Key.FindString(key); key != "" {
				return key, nil
			}
			if d == nil {
				return "", errors.New("that is not a token: it looks like " + k.Like)
			}
			typed = nil // the clipboard may still bring it
		case <-time.After(clipboardEvery):
		}
	}
}

// connectPhone is "connect my phone", said at the computer. The phone needs
// nothing but the private network the user's computers are on already.
func (j *voiceHub) connectPhone(messages, again bool) (string, error) {
	if messages {
		return j.connectChat(again)
	}
	page := "http://" + daemon.LocalAddr() + "/phone"
	if d := j.deskTools.Desktop; d == nil || d.OpenTarget(page) != nil {
		return "Open " + page + " on this computer. It shows what to do.", nil
	}
	own, err := ownNetwork(context.Background())
	return "It's on your screen. " + phoneStep(own, err, "", "").Line, nil
}

// connectChat has Axon write to the user in a chat app, which also reaches
// them when Axon is not open on the phone.
func (j *voiceHub) connectChat(again bool) (string, error) {
	if !again && phone.Connected(knownChat()) {
		return "", errors.New("a chat is connected already. Ask whether they want another one instead")
	}
	k := phoneKinds()[0]
	if !j.pairing.CompareAndSwap(false, true) {
		return k.Name + " is open already. Copy the token it gives you, and I'll pick it up.", nil
	}
	d := j.deskTools.Desktop
	go func() {
		defer j.pairing.Store(false)
		ctx, cancel := context.WithTimeout(context.Background(), connectLimit)
		defer cancel()
		j.say(pairPhone(ctx, d, k, j.say))
	}()
	return askForKey(d, k) + " Then copy the token it gives you. I'll pick it up by myself.", nil
}

// pairPhone goes from the copied token to a connected phone and returns how it
// ended, in words for the user.
func pairPhone(ctx context.Context, d desk.DesktopController, k phone.Kind, say func(string)) string {
	key, err := takeKey(ctx, d, k, nil)
	if err != nil {
		return "" // they let it be
	}
	err = phone.Connect(ctx, k, key, knownChat(), func(link string) {
		if d.OpenTarget(link) != nil {
			say("I have it, but I couldn't open " + k.Name + ". Look up what you just made there and " + k.Last + ".")
			return
		}
		say("Got it. Now " + k.Last + " in " + k.Name + ".")
	})
	switch {
	case err == nil:
		return "The chat is connected. I'll tell you there when something is done and you're away."
	case ctx.Err() != nil:
		return "The chat isn't connected: the last step was to " + k.Last + ", and nobody did. Say message me on my phone to try again."
	}
	fmt.Println("phone:", err)
	if !errors.Is(err, phone.ErrRefused) {
		return "The chat isn't connected: I can't reach " + k.Name + " right now. Say message me on my phone to try again."
	}
	return "The chat isn't connected: " + k.Name + " didn't accept that token. Say message me on my phone to try again."
}

// say speaks a line when nothing else is being said.
func (j *voiceHub) say(line string) {
	if j.ctl != nil && strings.TrimSpace(line) != "" {
		j.ctl.post(vevent{kind: evSpeak, text: line})
	}
}
