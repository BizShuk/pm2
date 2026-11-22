package remote

import (
	"encoding/json"
	"io"
	"sync"

	"github.com/bizshuk/pm2/model"
)

// FrameType discriminates multiplexed messages on a daemon-to-daemon TCP socket.
type FrameType string

const (
	FrameHello    FrameType = "hello"
	FrameHelloOK  FrameType = "hello_ok"
	FrameReq      FrameType = "req"
	FrameResp     FrameType = "resp"
	FrameSubOpen  FrameType = "sub_open"
	FrameSubChunk FrameType = "sub_chunk"
	FrameSubClose FrameType = "sub_close"
	FramePing     FrameType = "ping"
	FramePong     FrameType = "pong"
)

// Frame is one newline-delimited JSON envelope sent over a remote daemon socket.
type Frame struct {
	Type     FrameType              `json:"type"`
	ID       uint64                 `json:"id,omitempty"`
	Hostname string                 `json:"hostname,omitempty"`
	Version  string                 `json:"version,omitempty"`
	Error    string                 `json:"error,omitempty"`
	Request  *model.Request         `json:"request,omitempty"`
	Response *model.Response        `json:"response,omitempty"`
	SubReq   *model.LogSubscribeReq `json:"sub_req,omitempty"`
	Chunk    *model.LogChunk        `json:"chunk,omitempty"`
	Dropped  uint64                 `json:"dropped,omitempty"`
}

// frameWriter serialises writes to a net.Conn so concurrent RPC responses,
// log chunks, and heartbeats never interleave bytes.
type frameWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func newFrameWriter(w io.Writer) *frameWriter {
	return &frameWriter{w: w}
}

func (fw *frameWriter) Write(f Frame) error {
	data, err := json.Marshal(f)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	fw.mu.Lock()
	defer fw.mu.Unlock()
	_, err = fw.w.Write(data)
	return err
}
