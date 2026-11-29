package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestTaskPauseResume(t *testing.T) {
	tk := &Task{}
	tk.Start("テスト生成", 10)
	if tk.Paused() {
		t.Fatal("開始直後に一時停止になっている")
	}

	// 一時停止ファイルの連携テスト
	pf := filepath.Join(t.TempDir(), "pause.flag")
	tk.SetPauseFile(pf)
	if _, err := os.Stat(pf); err == nil {
		t.Fatal("未停止なのに pause.flag が作られている")
	}

	// 一時停止 → ファイルが作成され、WaitIfPaused が待機する
	if !tk.Pause() || !tk.Paused() {
		t.Fatal("Pause() が有効にならない")
	}
	if _, err := os.Stat(pf); err != nil {
		t.Fatalf("Pause() 後に pause.flag が作られない: %v", err)
	}

	doneCh := make(chan bool, 1)
	go func() {
		doneCh <- tk.WaitIfPaused()
	}()

	select {
	case <-doneCh:
		t.Fatal("一時停止中なのに WaitIfPaused が抜けた")
	case <-time.After(250 * time.Millisecond):
	}

	// 再開 → pause.flag が削除され、WaitIfPaused が false で戻る
	if !tk.Resume() || tk.Paused() {
		t.Fatal("Resume() で解除されない")
	}
	if _, err := os.Stat(pf); err == nil {
		t.Fatal("Resume() 後も pause.flag が残っている")
	}

	select {
	case cancelled := <-doneCh:
		if cancelled {
			t.Fatal("Resume() 後に cancelled=true で返った")
		}
	case <-time.After(1 * time.Second):
		t.Fatal("Resume() 後に WaitIfPaused が戻らない")
	}

	// 一時停止中に Cancel() を呼ぶとデッドロックせず cancelled=true で抜け、pause.flag も消える
	tk.Pause()
	doneCh2 := make(chan bool, 1)
	go func() {
		doneCh2 <- tk.WaitIfPaused()
	}()
	time.Sleep(150 * time.Millisecond)
	tk.Cancel()
	if tk.Paused() {
		t.Fatal("Cancel() 後も Paused() が true")
	}
	if _, err := os.Stat(pf); err == nil {
		t.Fatal("Cancel() 後も pause.flag が残っている")
	}
	select {
	case cancelled := <-doneCh2:
		if !cancelled {
			t.Fatal("Cancel() 後に cancelled=false で返った")
		}
	case <-time.After(1 * time.Second):
		t.Fatal("Cancel() 後に WaitIfPaused が戻らない")
	}

	tk.Finish(nil)
}
