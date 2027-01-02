package host

import (
	axon "github.com/atakang7/axon/v2/runtime"
	"net/http"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/acp/home"
)

// An agent its daemon started keeps its records through that daemon, which
// holds the database's password.
func init() {
	axon.SetRecordsRoad(sync.OnceValues(func() (string, *http.Client) {
		daemon, err := home.OpenAgent("records")
		if err != nil {
			return "https://" + home.Addr() + home.RecordsPath, http.DefaultClient // it refuses whoever shows no key
		}
		return daemon.URL + home.RecordsPath, &http.Client{Transport: daemon.HTTP.Transport, Timeout: time.Minute}
	}))
}
