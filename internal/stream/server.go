package stream

import (
	"net"
	"sync"
	"sync/atomic"
)

// Hub holds the most recently captured raw frame and wakes waiting viewers when
// a new one arrives. The host's capture loop calls Publish; each viewer
// goroutine calls Wait. Viewers always receive the latest frame — if one falls
// behind, intermediate frames are simply skipped.
type Hub struct {
	mu      sync.Mutex
	cond    *sync.Cond
	buf     []byte
	w, h    int
	stride  int
	seq     uint64
	closed  bool
	viewers atomic.Int64
}

// NewHub returns an empty Hub ready for Publish/Wait.
func NewHub() *Hub {
	h := &Hub{}
	h.cond = sync.NewCond(&h.mu)
	return h
}

// Publish stores a copy of frame as the latest image and wakes all viewers. The
// copy means the caller may reuse frame (e.g. a recycled mmap buffer) at once.
func (h *Hub) Publish(frame []byte, w, height, stride int) {
	h.mu.Lock()
	if cap(h.buf) < len(frame) {
		h.buf = make([]byte, len(frame))
	}
	h.buf = h.buf[:len(frame)]
	copy(h.buf, frame)
	h.w, h.h, h.stride = w, height, stride
	h.seq++
	h.mu.Unlock()
	h.cond.Broadcast()
}

// Wait blocks until a frame newer than last is available, then returns a private
// copy of it and its sequence number. ok is false once the Hub is closed.
func (h *Hub) Wait(last uint64) (frame []byte, w, height, stride int, seq uint64, ok bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for h.seq == last && !h.closed {
		h.cond.Wait()
	}
	if h.closed {
		return nil, 0, 0, 0, 0, false
	}
	frame = make([]byte, len(h.buf))
	copy(frame, h.buf)
	return frame, h.w, h.h, h.stride, h.seq, true
}

// Close releases every waiting viewer.
func (h *Hub) Close() {
	h.mu.Lock()
	h.closed = true
	h.mu.Unlock()
	h.cond.Broadcast()
}

// Viewers returns the number of currently connected viewers.
func (h *Hub) Viewers() int { return int(h.viewers.Load()) }

// RenderFunc turns one raw YUYV frame into a ready-to-print payload.
type RenderFunc func(frame []byte, srcW, srcH, stride int) []byte

// Factory builds a per-viewer RenderFunc from that viewer's handshake (so each
// viewer is rendered at its own terminal size, with its own Renderer state).
type Factory func(h Handshake) RenderFunc

// Serve accepts viewers on ln until ln is closed, streaming hub frames to each.
func Serve(ln net.Listener, hub *Hub, factory Factory) error {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return err
		}
		go serveConn(conn, hub, factory)
	}
}

func serveConn(conn net.Conn, hub *Hub, factory Factory) {
	defer conn.Close()

	hs, err := ReadHandshake(conn)
	if err != nil {
		return
	}
	render := factory(hs)

	hub.viewers.Add(1)
	defer hub.viewers.Add(-1)

	var last uint64
	for {
		frame, w, h, stride, seq, ok := hub.Wait(last)
		if !ok {
			return // hub closed
		}
		last = seq
		if err := WriteFrame(conn, render(frame, w, h, stride)); err != nil {
			return // viewer disconnected or slow link broke
		}
	}
}
