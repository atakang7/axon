package axon

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/http/httptrace"
)

// A daemon found by looking around the network could be anyone. Before it gets
// the token or project files it must be this machine, one the user configured,
// a peer the private network vouches for, or prove it holds the same token.

// EnvChallengeHeader carries a random value on /status. A daemon with a token
// answers it in EnvProofHeader with EnvProof.
const (
	EnvChallengeHeader = "X-Axon-Env-Challenge"
	EnvProofHeader     = "X-Axon-Env-Proof"
)

// EnvProof shows that whoever answers at addr (the ip:port of its end of the
// connection) holds token, without revealing it. The address is part of the
// proof, so a machine in between cannot pass on another daemon's answer.
func EnvProof(token, challenge, addr string) string {
	mac := hmac.New(sha256.New, []byte(token))
	fmt.Fprintf(mac, "axon-env\n%s\n%s", challenge, addr)
	return hex.EncodeToString(mac.Sum(nil))
}

// challenge adds a fresh challenge to req and returns the check for its answer.
func (e *Envs) challenge(req *http.Request) (*http.Request, func(*http.Response) bool) {
	if e.Token == "" {
		return req, func(*http.Response) bool { return false }
	}
	nonce := rand.Text()
	req.Header.Set(EnvChallengeHeader, nonce)
	var reached string
	req = req.WithContext(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{
		GotConn: func(c httptrace.GotConnInfo) { reached = c.Conn.RemoteAddr().String() },
	}))
	return req, func(resp *http.Response) bool {
		return hmac.Equal([]byte(resp.Header.Get(EnvProofHeader)), []byte(EnvProof(e.Token, nonce, reached)))
	}
}

// named reports whether addr is this machine or one the user configured.
func (e *Envs) named(addr string) bool {
	if addr == LocalEnvAddr() {
		return true
	}
	for _, a := range e.Addrs {
		if a == addr {
			return true
		}
	}
	host, _, _ := net.SplitHostPort(addr)
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (e *Envs) trusts(ctx context.Context, addr string, proven bool) bool {
	return proven || e.named(addr) || (e.TrustPeer != nil && e.TrustPeer(ctx, addr))
}

// Trusted reports whether st, as Discover returned it, may be given the token,
// files or work.
func (st EnvStatus) Trusted() bool { return st.trusted }

func (st EnvStatus) mustTrust() error {
	if st.trusted {
		return nil
	}
	return fmt.Errorf("%s at %s has not proven it is yours, so nothing was sent to it: set the same AXON_ENVD_TOKEN on both machines (and update axon there), or add %s to AXON_ENVS", st.Name, st.Addr, st.Addr)
}
