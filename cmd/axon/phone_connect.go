package main

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/internal/desk"
	"github.com/atakang7/axon/v2/internal/phone"
)

// Connecting a phone takes a bot of the user's own, which only they can make.
// Axon opens the right place and picks up the rest: nothing is typed, and no
// terminal is needed.

const newBot = "https://t.me/BotFather?text=%2Fnewbot"

var (
	botTokenRe     = regexp.MustCompile(`\b\d{6,12}:[A-Za-z0-9_-]{30,50}`)
	clipboardEvery = 500 * time.Millisecond
	connectLimit   = 15 * time.Minute
)

// askForBot opens Telegram where a bot is made and says what to do there.
func askForBot(d desk.DesktopController) string {
	if d != nil && d.OpenTarget(newBot) == nil {
		return "Telegram is opening. Send the message that is ready there, and answer its two questions with any name; the second has to end in bot."
	}
	return "In Telegram, open @BotFather, send /newbot and pick any name; the second has to end in bot."
}

// takeToken waits until the user has copied the bot's token, or typed it. It
// does not stay on the clipboard.
func takeToken(ctx context.Context, d desk.DesktopController, typed <-chan string) (string, error) {
	for {
		if d != nil {
			if text, err := d.GetClipboard(); err == nil {
				if token := botTokenRe.FindString(text); token != "" {
					_ = d.SetClipboard("")
					return token, nil
				}
			}
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case token := <-typed:
			if token = botTokenRe.FindString(token); token != "" {
				return token, nil
			}
			if d == nil {
				return "", errors.New("that is not a token: it looks like 123456789:AbC…")
			}
			typed = nil // the clipboard may still bring it
		case <-time.After(clipboardEvery):
		}
	}
}

// connectPhone is "connect my phone", said at the computer.
func (j *voiceHub) connectPhone(again bool) (string, error) {
	if !again && phone.Connected(phoneFile()) {
		return "", errors.New("a phone is connected already. Ask whether they want another one instead")
	}
	if !j.pairing.CompareAndSwap(false, true) {
		return "Telegram is open already. Copy the token it gives you, and I'll pick it up.", nil
	}
	d := j.deskTools.Desktop
	go func() {
		defer j.pairing.Store(false)
		ctx, cancel := context.WithTimeout(context.Background(), connectLimit)
		defer cancel()
		j.say(pairPhone(ctx, d, phone.Bot{Base: telegramURL()}, j.say))
	}()
	return askForBot(d) + " Then copy the token it gives you. I'll pick it up by myself.", nil
}

// pairPhone goes from the copied token to a connected phone and returns how it
// ended, in words for the user.
func pairPhone(ctx context.Context, d desk.DesktopController, bot phone.Bot, say func(string)) string {
	token, err := takeToken(ctx, d, nil)
	if err != nil {
		return "" // they let it be
	}
	bot.Token = token
	err = phone.Pair(ctx, bot, phoneFile(), func(link string) {
		if d.OpenTarget(link) != nil {
			say("I have it, but I couldn't open Telegram. Look up your new bot there and press Start.")
			return
		}
		say("Got it. Now press Start in Telegram.")
	})
	switch {
	case err == nil:
		return "Your phone is connected. I'll tell you there when something is done and you're away."
	case ctx.Err() != nil:
		return "Your phone isn't connected: nobody pressed Start. Say connect my phone to try again."
	}
	fmt.Println("phone:", err)
	if !phone.Refused(err) {
		return "Your phone isn't connected: I can't reach Telegram right now. Say connect my phone to try again."
	}
	return "Your phone isn't connected: Telegram didn't accept that token. Say connect my phone to try again."
}

// say speaks a line when nothing else is being said.
func (j *voiceHub) say(line string) {
	if j.ctl != nil && strings.TrimSpace(line) != "" {
		j.ctl.post(vevent{kind: evSpeak, text: line})
	}
}
