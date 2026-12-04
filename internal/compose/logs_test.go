package compose

import "testing"

func TestParseLogs(t *testing.T) {
	out := "inst_x-web-1  | 2026-12-03T00:47:01.123456789Z server started on :3000\n" +
		"inst_x-db-1   | 2026-12-03T00:47:02Z \n" +
		"inst_x-web-1  | 2026-12-03T00:47:03.5Z GET / 200 | 3ms\n" +
		"warning: something without prefix\n"
	lines := ParseLogs(out)
	if len(lines) != 4 {
		t.Fatalf("lines = %+v", lines)
	}
	if lines[0].Container != "inst_x-web-1" || lines[0].Time != "2026-12-03T00:47:01.123456789Z" || lines[0].Text != "server started on :3000" {
		t.Fatalf("line0 = %+v", lines[0])
	}
	if lines[2].Text != "GET / 200 | 3ms" {
		t.Fatalf("pipe inside message = %+v", lines[2])
	}
	if lines[3].Container != "" || lines[3].Text != "warning: something without prefix" {
		t.Fatalf("line3 = %+v", lines[3])
	}
}
