package report_test

import (
	"os"
	"path/filepath"
	"testing"

	"tollclear/audit"
	"tollclear/clear"
	"tollclear/reconstruct"
	"tollclear/report"
	"tollclear/testutil"
)

func TestWriteDailyFiles(t *testing.T) {
	trips := testutil.DemoTrips(t)
	svc, err := clear.New(testutil.DemoNetwork(t), reconstruct.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	rep := svc.RunDaily("2026-12-07", "2026-12-07T20:00:00+08:00", trips, audit.Config{
		Rate: 0, ForceIDs: []string{"T-20261207-009"},
	})
	dir := t.TempDir()
	files, err := report.WriteDaily(dir, "2026-12-07", rep)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 3 {
		t.Fatalf("应写出 3 个文件，得到 %d: %v", len(files), files)
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("读取 %s 失败: %v", f, err)
		}
		if len(b) == 0 {
			t.Errorf("文件 %s 为空", f)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "clearing_2026-12-07.json")); err != nil {
		t.Errorf("JSON 报告缺失: %v", err)
	}
}
