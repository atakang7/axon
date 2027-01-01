package client

import (
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"fmt"
	"net/http/httptrace"
	"net/textproto"

	"github.com/atakang7/axon/v2/acp/home"
	"github.com/atakang7/axon/v2/daemon/trust"
)

// A daemon found by looking around the network could be anyone. Before it gets
// a command or project files, its key must be one you approved on this machine.

// recognise marks st as trusted when its key is approved here, under the name
// you approved it with. One that is not is noted as waiting for your yes.
func (e *Envs) recognise(st *Status, cert *x509.Certificate) {
	pub, ok := cert.PublicKey.(ed25519.PublicKey)
	if !ok {
		return
	}
	if e.Keys.IsSelf(pub) {
		st.trusted = true
		return
	}
	if name, ok := e.Keys.Name(pub); ok {
		st.Name, st.trusted = name, true
		return
	}
	e.Keys.Waiting.Add(st.Name, pub, st.Addr)
}

// Trusted reports whether st, as Discover returned it, may be given files or
// work.
func (st Status) Trusted() bool { return st.trusted }

func (st Status) mustTrust() error {
	if !st.trusted {
		return fmt.Errorf("%s at %s is not approved on this machine, so nothing was sent to it: run `axon key approve %s` here", st.Name, st.Addr, st.Name)
	}
	if st.Waiting {
		return fmt.Errorf("%s does not know this machine yet: run `axon key approve %s` there", st.Name, home.MachineName())
	}
	return nil
}

// As opens this machine's keys as one of its apps or agents. Without a readable
// key it returns nil, and nothing answers.
func As(kind, name string) *trust.Keys {
	keys, err := trust.Open("", home.MachineName())
	if err != nil {
		return nil
	}
	as, err := keys.As(kind, name)
	if err != nil {
		return nil
	}
	return as
}

// AskingHeader comes ahead of an answer while a person there is being asked to
// let the caller in. It holds the question's id, and is gone once they answered.
const AskingHeader = "X-Axon-Asking"

// WhileAsking has the calls made under ctx report when such a question opens
// (true) and when it is answered (false).
func WhileAsking(ctx context.Context, report func(bool)) context.Context {
	return httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		Got1xxResponse: func(_ int, h textproto.MIMEHeader) error {
			report(h.Get(AskingHeader) != "")
			return nil
		},
	})
}
