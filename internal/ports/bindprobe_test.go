package ports

import (
	"net"
	"testing"
)

func TestCheckLocalPortBusy(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port

	if !CheckLocalPortBusy("tcp", "127.0.0.1", port) {
		_ = ln.Close()
		t.Fatalf("expected port %d to be reported busy while listener is open", port)
	}
	if !CheckLocalPortBusy("http", "0.0.0.0", port) {
		_ = ln.Close()
		t.Fatalf("expected wildcard probe to detect 127.0.0.1:%d listener", port)
	}
	_ = ln.Close()

	if CheckLocalPortBusy("tcp", "127.0.0.1", port) {
		t.Fatalf("expected port %d to be free after listener closed", port)
	}
}
