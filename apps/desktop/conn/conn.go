// Package conn is Axon Desktop's view of this machine's Axon.
package conn

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/atakang7/axon/acp"
	"github.com/atakang7/axon/acp/home"
)

// QuestionView is a permission question waiting on a daemon, flattened for UI display.
type QuestionView struct {
	Seq        uint64       `json:"seq"`
	Machine    string       `json:"machine"`
	Addr       string       `json:"addr"`
	QuestionID string       `json:"question_id"`
	Agent      string       `json:"agent"`
	Title      string       `json:"title"`
	Who        string       `json:"who"`
	What       string       `json:"what"`
	Where      string       `json:"where"`
	Capability string       `json:"capability"`
	Options    []acp.Answer `json:"options"`
}

// MachineView is one discovered Axon daemon together with its live agents,
// open permission questions, and machine rules.
type MachineView struct {
	Name         string            `json:"name"`
	Addr         string            `json:"addr"`
	OS           string            `json:"os"`
	Arch         string            `json:"arch"`
	Folder       string            `json:"folder,omitempty"`
	Trusted      bool              `json:"trusted"`
	Waiting      bool              `json:"waiting"`
	Online       bool              `json:"online"`
	JoinRequired bool              `json:"join_required,omitempty"`
	Error        string            `json:"error,omitempty"`
	Agents       []home.Card       `json:"agents"`
	Questions    []QuestionView    `json:"questions"`
	Rules        map[string]string `json:"rules"`
	RulesVersion int               `json:"rules_version"`
}

// RelayUpdate is emitted when a daemon reports a new
// permission question or an answered question.
type RelayUpdate struct {
	Type       string        `json:"type"` // "question" or "answered"
	Machine    string        `json:"machine"`
	Addr       string        `json:"addr"`
	QuestionID string        `json:"question_id"`
	Question   *QuestionView `json:"question,omitempty"`
}

// Client is the way to this machine's daemon, which reaches the others.
type Client struct{ home *home.Home }

// Of is a client of the daemon h is a way to.
func Of(h *home.Home) *Client { return &Client{home: h} }

// New opens it with Desktop's own key.
func New() (*Client, error) {
	h, err := home.Open("desktop")
	if err != nil {
		return nil, fmt.Errorf("desktop key unavailable: %w", err)
	}
	return Of(h), nil
}

// Discover returns each machine with its live agents, its waiting questions and
// its rules.
func (c *Client) Discover(ctx context.Context) []MachineView {
	machines, err := c.home.Machines(ctx)
	if err != nil {
		return []MachineView{}
	}
	views := make([]MachineView, len(machines))
	var wg sync.WaitGroup
	for i, m := range machines {
		v := &views[i]
		*v = MachineView{
			Name: m.Name, Addr: m.Addr, OS: m.OS, Arch: m.Arch, Folder: m.Folder,
			Trusted: m.Trusted, Waiting: m.Waiting, Online: true,
			Agents: []home.Card{}, Questions: []QuestionView{}, Rules: map[string]string{},
		}
		if !m.Trusted || m.Waiting {
			continue
		}
		wg.Go(func() {
			var errs []string
			failed := func(what string, err error) bool {
				if err != nil {
					v.JoinRequired = v.JoinRequired || home.IsForbidden(err)
					errs = append(errs, what+": "+err.Error())
				}
				return err != nil
			}
			if agents, err := c.home.Agents(ctx, m.Addr); !failed("agents", err) {
				v.Agents = agents
			}
			if open, err := c.home.Questions(ctx, m.Addr); !failed("questions", err) {
				for _, ev := range open {
					v.Questions = append(v.Questions, view(ev, m.Name, m.Addr))
				}
			}
			if rules, err := c.home.Rules(ctx, m.Addr); !failed("rules", err) {
				if rules.Rules != nil {
					v.Rules = rules.Rules
				}
				v.RulesVersion = rules.Version
			}
			v.Error = strings.Join(errs, "; ")
		})
	}
	wg.Wait()
	return views
}

// Answer settles a question with allow_once, allow_always or reject_once.
func (c *Client) Answer(ctx context.Context, addr, questionID, optionID string) error {
	switch optionID {
	case "allow_once", "allow_always", "reject_once":
	default:
		return fmt.Errorf("invalid option_id %q: must be allow_once, allow_always, or reject_once", optionID)
	}
	return c.home.Answer(ctx, addr, home.Answer{QuestionID: questionID, OptionID: optionID})
}

// SetRule makes one rule of a machine free, ask or never.
func (c *Client) SetRule(ctx context.Context, addr, door, who, rule string) (home.Member, error) {
	rule = strings.ToLower(strings.TrimSpace(rule))
	switch rule {
	case "free", "ask", "never":
	default:
		return home.Member{}, fmt.Errorf("invalid rule %q: must be free, ask, or never", rule)
	}
	return c.home.SetRule(ctx, addr, home.Rule{Door: strings.TrimSpace(door), Who: strings.TrimSpace(who), Rule: rule})
}

// StreamEvents tells of every question on a machine, and every answer, until ctx
// ends.
func (c *Client) StreamEvents(ctx context.Context, addr, machine string, onUpdate func(RelayUpdate)) error {
	return c.home.Events(ctx, addr, func(ev home.Event) {
		u := RelayUpdate{Machine: machine, Addr: addr, QuestionID: ev.QuestionID}
		switch ev.Method {
		case acp.MethodAsk:
			q := view(ev, machine, addr)
			u.Type, u.Question = "question", &q
		case home.MethodAnswered:
			u.Type = "answered"
		default:
			return
		}
		onUpdate(u)
	})
}

// Joined says whether there is a Hub and whether it knows Desktop.
func (c *Client) Joined(ctx context.Context) home.Joined {
	j, _ := c.home.Joined(ctx)
	return j
}

// Join asks the Hub to let Desktop in. Somebody it trusts has to say yes.
func (c *Client) Join(ctx context.Context) (home.Joined, error) { return c.home.Join(ctx) }

func view(ev home.Event, machine, addr string) QuestionView {
	p, q := home.PermissionOf(ev)
	if p.Where == "" {
		p.Where = machine
	}
	return QuestionView{
		Seq: ev.Seq, Machine: machine, Addr: addr, QuestionID: ev.QuestionID, Agent: ev.Agent,
		Title: q.ToolCall.Title, Who: p.Who, What: p.What, Where: p.Where, Capability: p.Capability,
		Options: q.Options,
	}
}
