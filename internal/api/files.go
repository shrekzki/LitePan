package api

import (
	"crypto/rand"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"litepan/internal/domain"
	"litepan/internal/playback"
	"litepan/internal/strm"
)

type fileDTO struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	IsDir   bool   `json:"is_dir"`
	ModTime string `json:"mod_time,omitempty"`
}

func fileToDTO(f domain.FileItem) fileDTO {
	dto := fileDTO{ID: f.ID, Name: f.Name, Size: f.Size, IsDir: f.IsDir}
	dto.ModTime = FormatAPITime(f.ModTime)
	return dto
}

func (h *Handler) listFiles(w http.ResponseWriter, r *http.Request) {
	accID, err := parseQueryInt64(r, "account_id")
	if err != nil {
		writeErr(w, err)
		return
	}
	parent := r.URL.Query().Get("parent_id")
	path := r.URL.Query().Get("path")
	forceRefresh := r.URL.Query().Get("force_refresh") == "true"

	items, err := h.files.List(r.Context(), accID, parent, forceRefresh)
	if err != nil {
		writeErr(w, err)
		return
	}
	if h.strm != nil && path != "" && parent != "" {
		h.strm.ReconcileDirCache(r.Context(), accID, parent, path, items)
	}
	dtos := make([]fileDTO, 0, len(items))
	for _, it := range items {
		dtos = append(dtos, fileToDTO(it))
	}
	writeOK(w, map[string]any{"parent_id": parent, "items": dtos})
}

func (h *Handler) fileInfo(w http.ResponseWriter, r *http.Request) {
	accID, err := parseQueryInt64(r, "account_id")
	if err != nil {
		writeErr(w, err)
		return
	}
	fileID := r.URL.Query().Get("file_id")
	if fileID == "" {
		writeErr(w, domain.Errorf(domain.CodeValidation, "缺少 file_id"))
		return
	}
	info, err := h.files.Info(r.Context(), accID, fileID)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeOK(w, fileToDTO(*info))
}

// downloadFile 经播放网关解析直链：302 或 Range 代理。
func (h *Handler) downloadFile(w http.ResponseWriter, r *http.Request) {
	accID, err := parseQueryInt64(r, "account_id")
	if err != nil {
		writeErr(w, err)
		return
	}
	fileID := r.URL.Query().Get("file_id")
	if fileID == "" {
		writeErr(w, domain.Errorf(domain.CodeValidation, "缺少 file_id"))
		return
	}
	req := playback.Request{AccountID: accID, FileID: fileID}
	intent := playback.Intent{
		ForceProxy: r.URL.Query().Get("force_proxy") == "1",
		FileName:   r.URL.Query().Get("file_name"),
		Inline:     r.URL.Query().Get("inline") == "1",
	}
	if r.URL.Query().Get("redirect") == "0" {
		res, err := h.playback.Resolve(r.Context(), accID, fileID, r.UserAgent(), false, true)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeOK(w, map[string]any{"url": res.Link.URL})
		return
	}
	if err := h.playback.ServeHTTP(w, r, req, intent); err != nil {
		writeErr(w, err)
	}
}

var externalPlaybackSecret = []byte(rand.Text())

func localPlaybackPeer(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	return err == nil && net.ParseIP(host).IsLoopback()
}

func (h *Handler) issueExternalPlayback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	account, err := parseQueryInt64(r, "account_id")
	if err != nil || account <= 0 || strings.TrimSpace(q.Get("file_id")) == "" || !localPlaybackPeer(r) {
		writeErr(w, domain.Errf(domain.CodePermissionDenied))
		return
	}
	params := url.Values{
		"account_id": {strconv.FormatInt(account, 10)},
		"file_id":    {q.Get("file_id")},
		"file_name":  {q.Get("file_name")},
		"expires":    {strconv.FormatInt(time.Now().Add(12*time.Hour).Unix(), 10)},
	}
	params.Set("signature", strm.SignPath(params.Encode(), externalPlaybackSecret))
	w.Header().Set("Cache-Control", "no-store")
	writeOK(w, map[string]string{"path": "/api/files/external-play?" + params.Encode()})
}

func (h *Handler) externalPlayback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	signature := q.Get("signature")
	q.Del("signature")
	expires, err := strconv.ParseInt(q.Get("expires"), 10, 64)
	if err != nil || time.Now().Unix() >= expires || !localPlaybackPeer(r) ||
		!strm.VerifyPath(q.Encode(), signature, externalPlaybackSecret) {
		writeErr(w, domain.Errf(domain.CodePermissionDenied))
		return
	}
	account, err := parseQueryInt64(r, "account_id")
	if err != nil || h.playback == nil {
		writeErr(w, domain.Errf(domain.CodeNotImplement))
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	if err := h.playback.ServeHTTP(w, r, playback.Request{
		AccountID: account, FileID: q.Get("file_id"),
	}, playback.Intent{Inline: true, ForceProxy: true, FileName: q.Get("file_name")}); err != nil {
		writeErr(w, err)
	}
}
