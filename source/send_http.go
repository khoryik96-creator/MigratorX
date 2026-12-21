package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
)

// sendStatus is the Send to HyPlug panel: where it sends, and how far a send is.
func (a *App) sendStatus(w http.ResponseWriter, _ *http.Request) {
	a.mu.Lock()
	unlocked := a.unlocked
	state := a.send
	a.mu.Unlock()
	if !unlocked {
		failure(w, "Unlock the workspace first")
		return
	}
	settings, err := a.store.SendSettings()
	if err != nil {
		workspaceFailure(w)
		return
	}
	hint := ""
	if settings.Code != "" {
		hint = settings.Code[:min(len(settings.Code), 9)] + "…"
	}
	reply(w, 200, map[string]any{"address": settings.Address, "code": hint, "configured": settings.Address != "" && settings.Code != "", "state": state})
}

// sendSettings keeps HyPlug's address and a code (an empty code keeps the one saved).
func (a *App) sendSettings(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Address string `json:"address"`
		Code    string `json:"code"`
	}
	if !input(w, r, &in) {
		return
	}
	a.mu.Lock()
	ok := a.unlocked && !a.send.Sending
	a.mu.Unlock()
	if !ok {
		failure(w, "Unlock the workspace and wait for the send to finish first")
		return
	}
	address, err := hyplugAddress(in.Address)
	if err != nil {
		failure(w, err.Error())
		return
	}
	settings, err := a.store.SendSettings()
	if err != nil {
		workspaceFailure(w)
		return
	}
	if code := strings.TrimSpace(in.Code); code != "" {
		if !transferCode.MatchString(code) {
			failure(w, "Paste the whole code HyPlug showed (it starts with hpjx_)")
			return
		}
		settings.Code = code
	}
	if settings.Code == "" {
		failure(w, "Paste the code made in HyPlug's Settings › JobAdder import")
		return
	}
	if settings.Address != address {
		settings.LastSnapshot, settings.LastManifest = "", "" // another HyPlug: it holds none of it
	}
	settings.Address = address
	if err := a.store.SaveSendSettings(settings); err != nil {
		workspaceFailure(w)
		return
	}
	a.sendStatus(w, r)
}

// sendStart sends what HyPlug lacks, in the background.
func (a *App) sendStart(w http.ResponseWriter, _ *http.Request) {
	settings, err := a.store.SendSettings()
	if err != nil {
		workspaceFailure(w)
		return
	}
	if settings.Address == "" || settings.Code == "" {
		failure(w, "Enter HyPlug's address and a code first")
		return
	}
	a.mu.Lock()
	sending := a.send.Sending
	a.mu.Unlock()
	if sending || !a.beginTransfer() {
		failure(w, "Pause extraction and wait for other work to finish first")
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.mu.Lock()
	a.send = SendState{Sending: true, Phase: "Starting…"}
	a.sendCancel = cancel
	a.work.Add(1)
	a.mu.Unlock()
	h := &HyPlug{Base: settings.Address, Code: settings.Code, HTTP: a.hyplugHTTP}
	go func() {
		defer a.work.Done()
		defer cancel()
		err := a.sendExport(ctx, h, settings)
		a.sendUpdate(func(s *SendState) {
			s.Sending, s.Phase = false, ""
			switch {
			case errors.Is(err, context.Canceled):
				s.Message = "Stopped. Send again to go on from where it stopped."
			case err != nil:
				s.Error = err.Error() + " Send again to go on from where it stopped."
			}
		})
	}()
	reply(w, 202, map[string]bool{"ok": true})
}

// sendStop stops a send (what HyPlug holds stays; the next send goes on from there).
func (a *App) sendStop(w http.ResponseWriter, _ *http.Request) {
	a.mu.Lock()
	if a.sendCancel != nil {
		a.sendCancel()
	}
	a.mu.Unlock()
	reply(w, 200, map[string]bool{"ok": true})
}
