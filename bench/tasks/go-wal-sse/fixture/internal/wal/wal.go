package wal

import "errors"

// Event represents a single persisted event in the write-ahead log.
type Event struct {
	ID        uint64 `json:"id"`
	Topic     string `json:"topic"`
	Data      string `json:"data"`
	Timestamp int64  `json:"timestamp"`
}

// Log is an append-only, crash-recoverable write-ahead log.
type Log struct {
	path string
}

// Open opens or creates the WAL at path, recovering all valid records.
func Open(path string) (*Log, error) {
	return nil, errors.New("not implemented")
}

// Append durably appends a new event and returns it with its assigned ID.
func (l *Log) Append(topic, data string) (Event, error) {
	return Event{}, errors.New("not implemented")
}

// Replay returns all events with ID > afterID, optionally filtered by topic.
func (l *Log) Replay(afterID uint64, topic string) ([]Event, error) {
	return nil, errors.New("not implemented")
}

// Close flushes and closes the underlying log file.
func (l *Log) Close() error {
	return nil
}
