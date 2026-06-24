package stream

import "net"

// Connect dials addr and sends the handshake announcing this viewer's terminal
// size. The returned connection then delivers frames via ReadFrame.
func Connect(addr string, cols, rows int) (net.Conn, error) {
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		return nil, err
	}
	if err := WriteHandshake(conn, Handshake{Cols: uint16(cols), Rows: uint16(rows)}); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}
