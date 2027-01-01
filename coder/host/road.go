package host

import (
	"net/http"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/acp/home"
	"github.com/atakang7/axon/v2/acp/key"
	"github.com/atakang7/axon/v2/daemon/client"
	"github.com/atakang7/axon/v2/daemon/trust"
	"github.com/atakang7/axon/v2/internal/records"
)

// An agent its daemon started keeps its records through that daemon, which
// holds the database's password.
func init() {
	records.Road = func() (string, *http.Client) {
		return trust.URL(home.Addr()) + "/clickhouse/", recordsRoad()
	}
}

var recordsRoad = sync.OnceValue(func() *http.Client {
	return client.As(key.Agent, "records").Client(time.Minute)
})
