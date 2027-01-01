package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/acp"
	"github.com/atakang7/axon/v2/daemon/client"
	"github.com/atakang7/axon/v2/daemon/hub"
	"github.com/atakang7/axon/v2/daemon/relay"
	"github.com/atakang7/axon/v2/daemon/trust"
)

// allowCmd is `axon allow`: answer what waits for your yes on this machine, and
// see or change what it lets in.
//
//	axon allow                                 what waits, and the rules
//	axon allow <question> once|always|no       answer one
//	axon allow <door> free|ask|never [who]     change a rule, for everyone or one caller
//	axon allow "execute(rm *)" never           a rule about tools; see policy/rulebook.go
func allowCmd(args []string) error {
	fs := flag.NewFlagSet("allow", flag.ContinueOnError)
	at := fs.String("at", client.LocalAddr(), "this machine's daemon")
	if err := fs.Parse(args); err != nil {
		return err
	}
	keys, err := trust.Open("", client.MachineName())
	if err != nil {
		return err
	}
	road := keys.Client(15 * time.Second)
	call := func(method, path string, in, out any) error {
		body, _ := json.Marshal(in)
		req, err := http.NewRequest(method, trust.URL(*at)+path, bytes.NewReader(body))
		if err != nil {
			return err
		}
		res, err := road.Do(req)
		if err != nil {
			return err
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		if res.StatusCode >= 300 {
			return fmt.Errorf("%s", strings.TrimSpace(string(b)))
		}
		if out == nil {
			return nil
		}
		return json.Unmarshal(b, out)
	}
	word, say := fs.Arg(0), fs.Arg(1)
	switch {
	case word == "":
		var open []relay.Event
		if err := call("GET", "/v1/relay/questions", nil, &open); err != nil {
			return err
		}
		for _, ev := range open {
			var q acp.Question
			_ = json.Unmarshal(ev.Params, &q)
			fmt.Printf("waiting  %s  %s\n", ev.QuestionID, q.ToolCall.Title)
		}
		var m hub.Manifest
		if err := call("GET", "/v1/rules", nil, &m); err != nil {
			return err
		}
		for _, door := range slices.Sorted(maps.Keys(m.Rules)) {
			fmt.Printf("rule     %s: %s\n", door, m.Rules[door])
		}
		return nil
	case strings.HasPrefix(word, "q-"):
		option := map[string]string{"once": "allow_once", "always": "allow_always", "no": "reject_once"}[say]
		if option == "" {
			return fmt.Errorf("answer %s with once, always or no", word)
		}
		return call("POST", "/v1/relay/answer", relay.Answer{QuestionID: word, OptionID: option}, nil)
	}
	who := ""
	if fs.NArg() > 2 {
		who = strings.Join(fs.Args()[2:], " ")
	}
	return call("POST", "/v1/rules", map[string]string{"door": word, "rule": say, "who": who}, nil)
}
