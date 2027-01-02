package cli

import (
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"

	"github.com/atakang7/axon/v2/daemon/state"
	"github.com/atakang7/axon/v2/internal/datadir"
	"github.com/atakang7/axon/v2/internal/records"
)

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
		Records records.SinkConfig `yaml:"records"`
	}
	if err != nil || yaml.Unmarshal([]byte(os.ExpandEnv(string(b))), &settings) != nil {
		return nil
	}
	where := settings.Records
	if where.ClickHouse == "" && where.Git == "" && where.Dir == "" {
		where.ClickHouse = records.DefaultRecordsClickHouse
	}
	db, ok := records.FindClickHouse(where.NewSink())
	if !ok {
		return nil
	}
	return &state.ClickHouseStore{DB: db}
}

func settingsFiles() []string {
	for _, name := range []string{"AXON_SETTINGS", "AXON_CONFIG"} {
		if path := env(name); path != "" {
			return []string{path}
		}
	}
	return []string{filepath.Join(datadir.Config(), "settings.yaml"), filepath.Join(datadir.Config(), "axon.yaml")}
}
