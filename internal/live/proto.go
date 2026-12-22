// Package live is the server side of ntrecord's control plane: a local socket
// through which another process drives a running program and observes its
// screen, while the session is recorded. The protocol and a client are in the
// public package nimbleterminal.dev/ntrecord/live; this file parses requests.
package live

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
)

// Request is one line from a client: an id, an op and the op's arguments as
// the other top-level fields.
type Request struct {
	ID  json.RawMessage `json:"id,omitempty"` // a number or a string, echoed as sent
	Op  string          `json:"op"`
	raw []byte
}

// Response answers one Request.
type Response struct {
	ID     json.RawMessage `json:"id,omitempty"`
	OK     bool            `json:"ok"`
	Result any             `json:"result,omitempty"`
	Error  *Error          `json:"error,omitempty"`
}

// Errorf makes an *Error.
func Errorf(code, format string, a ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, a...)}
}

// maxRequest is the longest request line.
const maxRequest = 4 << 20

// readRequest reads a line of at most maxRequest bytes. A longer one is
// skipped to its end and reported, so the connection can go on.
func readRequest(rd *bufio.Reader) (line []byte, tooLong bool, err error) {
	for {
		part, err := rd.ReadSlice('\n')
		if !tooLong {
			line = append(line, part...)
			if len(line) > maxRequest+1 { // the newline doesn't count
				line, tooLong = nil, true
			}
		}
		switch {
		case err == nil:
			return line, tooLong, nil
		case err == bufio.ErrBufferFull:
		case err == io.EOF && (len(line) > 0 || tooLong):
			return line, tooLong, nil // the next read reports the end
		default:
			return nil, false, err
		}
	}
}

// DecodeRequest parses one request line. An unknown op is not an error here.
// With an error, the request still has its id if that could be read.
func DecodeRequest(line []byte) (Request, error) {
	var r Request
	if err := json.Unmarshal(line, &r); err != nil {
		return Request{}, Errorf(CodeBadRequest, "request is not a JSON object: %v", err)
	}
	if len(r.ID) > 0 && r.ID[0] != '"' && r.ID[0] != '-' && (r.ID[0] < '0' || r.ID[0] > '9') {
		return Request{}, Errorf(CodeBadRequest, "id %s: want a number or a string", r.ID)
	}
	if r.Op == "" {
		return Request{ID: r.ID}, Errorf(CodeBadRequest, "request has no op")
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
