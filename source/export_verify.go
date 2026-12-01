package main

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"io"
	"net/http"
	"time"
)

func (a *App) verifySavedZIP(w http.ResponseWriter, r *http.Request) {
	if !a.beginTransfer() {
		failure(w, "Pause other work to verify saved ZIPs")
		return
	}
	defer a.endTransfer()
	want, err := hex.DecodeString(r.Header.Get("X-HyPlug-Zip-SHA256"))
	if err != nil || len(want) != sha256.Size || r.ContentLength < 0 || r.ContentLength > maxSourceBytes+(2<<20) {
		failure(w, "Saved ZIP checksum or size is invalid")
		return
	}
	controller := http.NewResponseController(w)
	_ = controller.SetReadDeadline(time.Now().Add(2 * time.Minute))
	_ = controller.SetWriteDeadline(time.Time{})
	hash := sha256.New()
	n, err := io.Copy(hash, &uploadReader{http.MaxBytesReader(w, r.Body, r.ContentLength), controller})
	if err != nil || n != r.ContentLength {
		failure(w, "Could not read the complete ZIP")
		return
	}
	reply(w, http.StatusOK, map[string]bool{"verified": subtle.ConstantTimeCompare(hash.Sum(nil), want) == 1})
}
