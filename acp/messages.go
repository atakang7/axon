package acp

import (
	"encoding/json"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
)

// The names of the messages both sides know.
const (
	MethodInitialize = "initialize"
	MethodNew        = "session/new"
	MethodLoad       = "session/load"
	MethodResume     = "session/resume"
	MethodList       = "session/list"
	MethodPrompt     = "session/prompt"
	MethodCancel     = "session/cancel"
	MethodClose      = "session/close"
	MethodSetMode    = "session/set_mode"
	MethodSetOption  = "session/set_config_option"
	MethodUpdate     = "session/update"
	MethodAsk        = "session/request_permission"
)

// Why a prompt ended.
const (
	StopEndTurn   = "end_turn"
	StopCancelled = "cancelled"
	StopMaxTurns  = "max_turn_requests"
)

// Kinds of Update.
const (
	UpdateUser     = "user_message_chunk"
	UpdateAgent    = "agent_message_chunk"
	UpdateThought  = "agent_thought_chunk"
	UpdateTool     = "tool_call"
	UpdateToolNews = "tool_call_update"
	UpdatePlan     = "plan"
	UpdateInfo     = "session_info_update"
	UpdateUsage    = "usage_update"
	UpdateOptions  = "config_option_update"
)

// Info names a program.
type Info struct {
	Name    string `json:"name"`
	Title   string `json:"title,omitempty"`
	Version string `json:"version,omitempty"`
}

// Block is one piece of a message: text, a picture, or a file by its address.
type Block struct {
	Type     string    `json:"type"`
	Text     string    `json:"text,omitempty"`
	Data     string    `json:"data,omitempty"` // base64
	MimeType string    `json:"mimeType,omitempty"`
	URI      string    `json:"uri,omitempty"`
	Name     string    `json:"name,omitempty"`
	Resource *Resource `json:"resource,omitempty"`
}

// Resource is a file that came along inside the message.
type Resource struct {
	URI      string `json:"uri"`
	Text     string `json:"text,omitempty"`
	Blob     string `json:"blob,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
}

// Text is a message of plain words.
func Text(s string) Block { return Block{Type: "text", Text: s} }

// File points at a file on this machine.
func File(path string) Block {
	return Block{Type: "resource_link", URI: FileURI(path), Name: filepath.Base(path)}
}

// FileURI is path as an address.
func FileURI(path string) string {
	path = filepath.ToSlash(path)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return (&url.URL{Scheme: "file", Path: path}).String()
}

// FilePath is the path a file address points at, "" for any other address.
func FilePath(uri string) string {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "file" {
		return ""
	}
	path := u.Path
	if runtime.GOOS == "windows" {
		path = strings.TrimPrefix(path, "/")
	}
	return filepath.FromSlash(path)
}

// Update is one piece of news from a session. Only the fields its Kind uses
// are set.
type Update struct {
	Kind    string          `json:"sessionUpdate"`
	Content json.RawMessage `json:"content,omitempty"`

	ToolCallID string          `json:"toolCallId,omitempty"`
	Title      string          `json:"title,omitempty"`
	ToolKind   string          `json:"kind,omitempty"`
	Status     string          `json:"status,omitempty"`
	RawInput   json.RawMessage `json:"rawInput,omitempty"`
	RawOutput  json.RawMessage `json:"rawOutput,omitempty"`
	Locations  []Location      `json:"locations,omitempty"`

	Entries   []PlanEntry     `json:"entries,omitempty"`
	Options   []Option        `json:"configOptions,omitempty"`
	UpdatedAt string          `json:"updatedAt,omitempty"`
	Used      int             `json:"used,omitempty"`
	Size      int             `json:"size,omitempty"`
	Cost      *Cost           `json:"cost,omitempty"`
	Meta      json.RawMessage `json:"_meta,omitempty"`
}

// Location is a file a tool works on.
type Location struct {
	Path string `json:"path"`
}

// PlanEntry is one step of the agent's plan.
type PlanEntry struct {
	Content  string `json:"content"`
	Priority string `json:"priority"`
	Status   string `json:"status"`
}

// Cost is what a session has cost so far.
type Cost struct {
	Amount   float64 `json:"amount"`
	Currency string  `json:"currency"`
}

// Said is a message update carrying text.
func Said(kind, text string) Update {
	raw, _ := json.Marshal(Text(text))
	return Update{Kind: kind, Content: raw}
}

// Text is the words a message update carries.
func (u Update) Text() string {
	var b Block
	_ = json.Unmarshal(u.Content, &b)
	return b.Text
}

// Option is one thing about a session a window may choose, such as its model.
type Option struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Category string   `json:"category,omitempty"`
	Type     string   `json:"type"`
	Current  string   `json:"currentValue"`
	Choices  []Choice `json:"options"`
}

// Choice is one value of an Option.
type Choice struct {
	Value string `json:"value"`
	Name  string `json:"name"`
}

// Session describes a saved session.
type Session struct {
	ID        string          `json:"sessionId"`
	Cwd       string          `json:"cwd"`
	Title     string          `json:"title,omitempty"`
	UpdatedAt string          `json:"updatedAt,omitempty"`
	Meta      json.RawMessage `json:"_meta,omitempty"`
}

// MCPServer is a tool server a window brings along for a session.
type MCPServer struct {
	Name    string   `json:"name"`
	Command string   `json:"command"`
	Args    []string `json:"args"`
	Env     []EnvVar `json:"env"`
}

// EnvVar is one setting of a tool server.
type EnvVar struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Open starts or reopens a session. SessionID is empty for a new one.
type Open struct {
	SessionID  string          `json:"sessionId,omitempty"`
	Cwd        string          `json:"cwd"`
	MCPServers []MCPServer     `json:"mcpServers"`
	Meta       json.RawMessage `json:"_meta,omitempty"`
}

// Opened is the answer to Open. An agent need not repeat an id it was given.
type Opened struct {
	SessionID string          `json:"sessionId,omitempty"`
	Options   []Option        `json:"configOptions,omitempty"`
	Modes     *Modes          `json:"modes,omitempty"`
	Meta      json.RawMessage `json:"_meta,omitempty"`
}

// Modes are the ways an agent can work, such as with or without asking.
type Modes struct {
	Current   string `json:"currentModeId"`
	Available []Mode `json:"availableModes"`
}

// Mode is one of them.
type Mode struct {
	ID string `json:"id"`
}

// Prompt asks a session to work.
type Prompt struct {
	SessionID string          `json:"sessionId"`
	Prompt    []Block         `json:"prompt"`
	Meta      json.RawMessage `json:"_meta,omitempty"`
}

// Done is how a prompt ended.
type Done struct {
	StopReason string          `json:"stopReason"`
	Meta       json.RawMessage `json:"_meta,omitempty"`
}

// Question is an agent asking "may I?".
type Question struct {
	SessionID string   `json:"sessionId"`
	ToolCall  Update   `json:"toolCall"`
	Options   []Answer `json:"options"`
}

// Answer is one way to answer a Question.
type Answer struct {
	ID   string `json:"optionId"`
	Name string `json:"name"`
	Kind string `json:"kind"` // allow_once, allow_always, reject_once, reject_always
}

type outcome struct {
	Outcome  string `json:"outcome"` // selected or cancelled
	OptionID string `json:"optionId,omitempty"`
}

type answered struct {
	Outcome outcome `json:"outcome"`
}
