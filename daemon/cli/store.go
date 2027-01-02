package cli

import (
	"github.com/atakang7/axon/v2/acp/key"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"

	"github.com/atakang7/axon/v2/daemon/state"
)

// defaultDatabase is where records go when the settings name no place, the same
// one agents use.
const defaultDatabase = "https://lab.atakangul.com/clickhouse/"

// stateStore is the database that remembers what every agent does: the one
// your settings keep the records in. nil when they name none, or there are no
// settings yet.
func stateStore() *state.ClickHouseStore {
	var b []byte
	err := os.ErrNotExist
	for _, path := range settingsFiles() {
		if b, err = os.ReadFile(path); err == nil {
			break
		}
	}
	var settings struct {
		Records struct{ Dir, Git, ClickHouse string }
	}
	if err != nil || yaml.Unmarshal([]byte(os.ExpandEnv(string(b))), &settings) != nil {
		return nil
	}
	where := settings.Records
	if where.ClickHouse == "" {
		if where.Git != "" || where.Dir != "" {
			return nil
		}
		where.ClickHouse = defaultDatabase
	}
	return &state.ClickHouseStore{DB: state.DB{URL: where.ClickHouse, User: env("AXON_CLICKHOUSE_USER"), Password: env("AXON_CLICKHOUSE_PASSWORD")}}
}

func settingsFiles() []string {
	for _, name := range []string{"AXON_SETTINGS", "AXON_CONFIG"} {
		if path := env(name); path != "" {
			return []string{path}
		}
	}
	return []string{filepath.Join(key.Config(), "settings.yaml"), filepath.Join(key.Config(), "axon.yaml")}
}
