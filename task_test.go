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

// 残り時間は、進んでいない間は変わらない。一瞬で進んだ分（飛ばした分）は、速さに入れない
func TestTaskETAFrozenWhileStalled(t *testing.T) {
	tk := &Task{}
	tk.Start("x", 10)
	tk.mu.Lock()
	tk.Started = tk.Started.Add(-10 * time.Second)
	tk.mu.Unlock()
	tk.Set(1, 10, "")
	_, _, _, _, _, _, eta1 := tk.Snap()
	if eta1 < 85*time.Second || eta1 > 95*time.Second {
		t.Fatalf("残り時間: %v（約 90 秒のはず）", eta1)
	}
	tk.mu.Lock()
	tk.Started = tk.Started.Add(-60 * time.Second) // 1 分、進まなかった
	tk.mu.Unlock()
	if _, _, _, _, _, _, eta2 := tk.Snap(); eta2 != eta1 {
		t.Fatalf("進んでいないのに、残り時間が変わりました: %v → %v", eta1, eta2)
	}
	tk.Set(1, 10, "msg only")
	tk.Set(5, 10, "") // 一瞬で 4 件（飛ばした分）… 直前の 1 分の停止が入るので、速さには入る
	tk.Set(9, 10, "") // 一瞬で 4 件: 入れない
	if pi := tk.PerItem(); pi <= 0 {
		t.Fatal("1 件あたりの時間が出ません")
	}
	tk.SetNoETA()
	if _, _, _, _, _, _, eta := tk.Snap(); eta != 0 || tk.PerItem() != 0 {
		t.Fatal("NoETA なのに、残り時間が出ます")
	}
}
