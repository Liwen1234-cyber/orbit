package connlog

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseAndTailFile(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "core.log")
	content := "" +
		"time=\"2026-12-20T10:00:01Z\" level=info msg=\"[TCP] 127.0.0.1:50000 --> example.com:443 match GeoSite(cn) using DIRECT\"\n" +
		"time=\"2026-12-20T10:00:02Z\" level=info msg=\"[TCP] mihomo --> 1.1.1.1:443 match Match using DIRECT\"\n" +
		"time=\"2026-12-20T10:00:03Z\" level=info msg=\"[UDP] 127.0.0.1:50001 --> ads.example:443 match GeoSite(category-ads-all) using REJECT\"\n" +
		"time=\"2026-12-20T10:00:04Z\" level=info msg=\"[TCP] 127.0.0.1:50002 --> github.com:443 doesn't match any rule using SUB-EXIT[JP 01]\"\n"
	if err := os.WriteFile(logPath, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	res, err := TailFile(logPath, 0, 100)
	if err != nil {
		t.Fatalf("TailFile: %v", err)
	}
	if len(res.Entries) != 3 {
		t.Fatalf("got %d entries, want 3", len(res.Entries))
	}
	if res.Entries[0].Kind != Direct || res.Entries[0].RouteTag != "DIRECT" {
		t.Fatalf("entry 0 = %+v", res.Entries[0])
	}
	if res.Entries[1].Kind != Reject || res.Entries[1].RouteTag != "REJECT" {
		t.Fatalf("entry 1 = %+v", res.Entries[1])
	}
	if res.Entries[2].Kind != Proxy || res.Entries[2].Outbound != "SUB-EXIT[JP 01]" {
		t.Fatalf("entry 2 = %+v", res.Entries[2])
	}

	// Second tail at NextOffset should yield 0 new entries.
	res2, err := TailFile(logPath, res.NextOffset, 100)
	if err != nil {
		t.Fatalf("second TailFile: %v", err)
	}
	if len(res2.Entries) != 0 || res2.NextOffset != res.NextOffset {
		t.Fatalf("expected no new entries, got %+v", res2)
	}
}
