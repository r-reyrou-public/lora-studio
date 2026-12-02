package main

// プロジェクトの切り替え

// switchBlocker: 切り替えられない理由（作業の実行中など）。切り替えられるなら ""
func (a *App) switchBlocker() string {
	if a.ws == nil {
		return ""
	}
	if a.anyTaskRunning() {
		return T("作業が実行中です。停止してから、プロジェクトを切り替えてください")
	}
	if snap := a.colab.Snapshot(); snap.Running || snap.Terminating {
		return T("Colab の学習が実行中です。終わってから、プロジェクトを切り替えてください")
	}
	return ""
}

// leaveWorkspace: いまのプロジェクトを保存し、そのプロジェクトに結びついた画面の状態を捨てる（a.ws を差し替える直前に呼ぶ）
func (a *App) leaveWorkspace() {
	if a.ws != nil {
		_ = a.ws.Save() // 保存せずに切り替えても、入力中の設定が消えないように
	}
	a.verifyLoaded, a.verifyRows, a.verifyLoras = false, nil, ""
	a.autoConfirm, a.autoDelConfirm, a.s1ConfirmReset, a.discardConfirm = false, false, false, false
	a.popup = ""
}
