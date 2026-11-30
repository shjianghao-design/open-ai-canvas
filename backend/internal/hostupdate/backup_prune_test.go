package hostupdate

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// 备份目录必须有上限：多商户栈单份 ZIP 约 6GB，没有任何清理时
// 备份会无限增长直到把磁盘吃满，届时下一次升级会在磁盘空间检查处直接失败。
func TestPruneBackupsKeepsOnlyNewest(t *testing.T) {
	m := sourceManager(t)
	m.config.KeepBackups = 3
	dir := m.config.BackupDir
	files := []string{"backup-old1.zip", "backup-old2.zip", "backup-mid.zip", "backup-new1.zip", "backup-new2.zip"}
	// 按 i 递增写入时间，保证 new2 最新
	for index, name := range files {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		stamp := time.Now().Add(time.Duration(index) * time.Hour)
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	// 干扰项：非 .zip、目录、隐藏文件都不应被删
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "subdir"), 0o700); err != nil {
		t.Fatal(err)
	}

	keep := filepath.Join(dir, "backup-new2.zip")
	m.pruneBackups(keep)

	remaining, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	zips := 0
	for _, entry := range remaining {
		if filepath.Ext(entry.Name()) == ".zip" {
			zips++
		}
	}
	if zips != 3 {
		t.Fatalf("剩余 %d 份备份，期望 3 份", zips)
	}
	// 最新的三份应保留
	for _, name := range []string{"backup-new2.zip", "backup-new1.zip", "backup-mid.zip"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("应保留 %s：%v", name, err)
		}
	}
	// 干扰项不能被误删
	if _, err := os.Stat(filepath.Join(dir, "notes.txt")); err != nil {
		t.Fatal("普通文件被误删")
	}
	if info, err := os.Stat(filepath.Join(dir, "subdir")); err != nil || !info.IsDir() {
		t.Fatal("子目录被误删")
	}
}

// 当前备份本身即使不在「最新 N 份」里也不能被删掉：
// 它刚被创建但 Chtimes 尚未落盘边界时，排序可能不稳。
func TestPruneBackupsNeverDeletesGivenFile(t *testing.T) {
	m := sourceManager(t)
	m.config.KeepBackups = 1
	dir := m.config.BackupDir
	old := filepath.Join(dir, "backup-a.zip")
	newest := filepath.Join(dir, "backup-b.zip")
	for _, path := range []string{old, newest} {
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// 让 a 比 b 更旧，但把 a 作为 keep 传入
	if err := os.Chtimes(old, time.Now().Add(-time.Hour), time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	m.pruneBackups(old)
	if _, err := os.Stat(old); err != nil {
		t.Fatal("传入的 keep 文件被删除了")
	}
}

// 份数不超过上限时不应删除任何东西。
func TestPruneBackupsNoopWhenUnderLimit(t *testing.T) {
	m := sourceManager(t)
	m.config.KeepBackups = 5
	dir := m.config.BackupDir
	path := filepath.Join(dir, "backup-only.zip")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.pruneBackups(path)
	if _, err := os.Stat(path); err != nil {
		t.Fatal("未超限却删除了备份")
	}
}
