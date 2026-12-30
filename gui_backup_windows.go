//go:build windows

package main

import (
	"os"

	"github.com/lxn/walk"
)

func (u *natUI) exportConfigDialog() {
	data, err := encodeConfigBackup(u.m.set)
	if err != nil {
		u.addLog(tr("导出配置失败")+": "+err.Error(), true)
		return
	}
	dlg := new(walk.FileDialog)
	dlg.Title = tr("导出 Orbit 配置备份")
	dlg.Filter = "JSON 配置文件 (*.json)|*.json|所有文件 (*.*)|*.*"
	dlg.FilePath = "orbit-configuration.json"
	ok, err := dlg.ShowSave(u.mw)
	if err != nil {
		u.addLog(tr("打开保存对话框失败")+": "+err.Error(), true)
		return
	}
	if !ok || dlg.FilePath == "" {
		return
	}
	if err := os.WriteFile(dlg.FilePath, data, 0o600); err != nil {
		u.addLog(tr("写入配置备份失败")+": "+err.Error(), true)
		return
	}
	u.addLog(tr("已导出配置备份")+": "+dlg.FilePath, false)
}

func (u *natUI) importConfigDialog() {
	if u.m.connected || u.m.working {
		u.addLog(tr("请先断开连接后再导入配置备份"), true)
		return
	}
	dlg := new(walk.FileDialog)
	dlg.Title = tr("导入 Orbit 配置备份")
	dlg.Filter = "JSON 配置文件 (*.json)|*.json|所有文件 (*.*)|*.*"
	ok, err := dlg.ShowOpen(u.mw)
	if err != nil {
		u.addLog(tr("打开文件对话框失败")+": "+err.Error(), true)
		return
	}
	if !ok || dlg.FilePath == "" {
		return
	}
	raw, err := os.ReadFile(dlg.FilePath)
	if err != nil {
		u.addLog(tr("读取配置备份失败")+": "+err.Error(), true)
		return
	}
	backup, err := decodeConfigBackup(raw)
	if err != nil {
		u.addLog(tr("导入配置失败")+": "+err.Error(), true)
		return
	}
	next := applyConfigBackup(u.m.set, backup)
	if err := saveSettings(next); err != nil {
		u.addLog(tr("保存导入配置失败")+": "+err.Error(), true)
		return
	}
	u.m.set = next
	u.m.proto = next.Proto
	u.m.outerProto = next.OuterProto
	u.m.innerProto = next.InnerProto
	u.m.psiphon = next.Psiphon
	u.m.openvpn = next.OpenVPN
	u.addLog(tr("已导入配置备份（WARP 账号与日志未改动）")+": "+dlg.FilePath, false)
	u.invalidate()
}
