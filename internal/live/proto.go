// Package live is the server side of ntrecord's control plane: a local socket
// through which another process drives a running program and observes its
// screen, while the session is recorded. The protocol and a client are in the
// public package nimbleterminal.dev/ntrecord/live; this file parses requests.
package live

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// Request is one line from a client: an id, an op and the op's arguments as
// the other top-level fields.
type Request struct {
	ID  int    `json:"id"`
	Op  string `json:"op"`
	raw []byte
}

// Response answers one Request.
type Response struct {
	ID     int    `json:"id"`
	OK     bool   `json:"ok"`
	Result any    `json:"result,omitempty"`
	Error  *Error `json:"error,omitempty"`
}

// Errorf makes an *Error.
func Errorf(code, format string, a ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, a...)}
}

// DecodeRequest parses one request line. An unknown op is not an error here.
func DecodeRequest(line []byte) (Request, error) {
	var r Request
	if err := json.Unmarshal(line, &r); err != nil {
		return Request{}, Errorf(CodeBadRequest, "request is not a JSON object: %v", err)
	}
	if r.Op == "" {
		return Request{}, Errorf(CodeBadRequest, "request has no op")
	}
	r.raw = append([]byte(nil), line...)
	return r, nil
}

// Args returns the request's arguments: its fields other than id and op.
func (r Request) Args() json.RawMessage {
	var m map[string]json.RawMessage
	if json.Unmarshal(r.raw, &m) != nil {
		return nil
	}
	delete(m, "id")
	delete(m, "op")
	if len(m) == 0 {
		return nil
	}
	b, _ := json.Marshal(m)
	return b
}

// Bind decodes the arguments into v strictly: an unknown field is an error.
func (r Request) Bind(v any) error {
	args := r.Args()
	if args == nil {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(args))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return Errorf(CodeBadRequest, "%s: %v", r.Op, err)
	}
	return nil
}
