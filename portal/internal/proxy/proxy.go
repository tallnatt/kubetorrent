package proxy

import (
	"bytes"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
)

const portalTopBarHTML = `<style id="kt-portal-style">html,body{height:100vh !important;overflow:hidden !important;}#desktop{position:fixed !important;top:42px !important;left:0 !important;right:0 !important;bottom:0 !important;height:calc(100vh - 42px) !important;display:flex !important;flex-direction:column !important;}#desktopHeader{flex:0 0 auto !important;}#pageWrapper{flex:1 1 auto !important;height:auto !important;min-height:0 !important;overflow:hidden !important;position:relative !important;}#mainWindow{height:100% !important;max-height:100% !important;}#desktopFooterWrapper{flex:0 0 auto !important;position:relative !important;bottom:auto !important;}#kt-portal-bar{position:fixed;top:0;left:0;right:0;height:42px;z-index:999999;display:flex;align-items:center;justify-content:space-between;padding:0 16px;background:#0f172a;color:#f8fafc;border-bottom:1px solid #1e293b;box-sizing:border-box;font-family:system-ui,-apple-system,sans-serif;}#kt-portal-bar .kt-brand{font-size:14px;font-weight:600;letter-spacing:0.01em;}#kt-portal-bar .kt-actions{display:flex;align-items:center;gap:8px;}#kt-portal-bar .kt-btn{display:inline-flex;align-items:center;padding:5px 12px;border-radius:6px;font-size:12px;font-weight:500;text-decoration:none;border:1px solid #334155;color:#e2e8f0;background:#1e293b;}#kt-portal-bar .kt-btn:hover{background:#334155;}#kt-portal-bar .kt-btn-logout{border-color:#7f1d1d;color:#fecaca;background:#450a0a;}#kt-portal-bar .kt-btn-logout:hover{background:#7f1d1d;}</style><div id="kt-portal-bar"><span class="kt-brand">{{BRAND}}</span><div class="kt-actions"><a href="/account" class="kt-btn">Account</a><a href="/logout" class="kt-btn kt-btn-logout">Sign Out</a></div></div>`

type Router struct {
	mu      sync.RWMutex
	proxies map[string]*httputil.ReverseProxy
	brandFn func() string
}

func NewRouter() *Router {
	return &Router{
		proxies: make(map[string]*httputil.ReverseProxy),
	}
}

func (rt *Router) SetBrandFunc(fn func() string) {
	rt.mu.Lock()
	rt.brandFn = fn
	rt.mu.Unlock()
}

func (rt *Router) brandText() string {
	rt.mu.RLock()
	fn := rt.brandFn
	rt.mu.RUnlock()
	if fn != nil {
		if b := fn(); b != "" {
			return b
		}
	}
	return "KubeTorrent"
}

func (rt *Router) ServeUser(w http.ResponseWriter, r *http.Request, backendURL string) {
	if backendURL == "" {
		http.Error(w, "no backend configured for user", http.StatusBadGateway)
		return
	}

	p, err := rt.getOrCreate(backendURL)
	if err != nil {
		http.Error(w, fmt.Sprintf("invalid backend URL: %v", err), http.StatusBadGateway)
		return
	}
	p.ServeHTTP(w, r)
}

func (rt *Router) getOrCreate(rawURL string) (*httputil.ReverseProxy, error) {
	rt.mu.RLock()
	p, ok := rt.proxies[rawURL]
	rt.mu.RUnlock()
	if ok {
		return p, nil
	}

	target, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}

	rp := httputil.NewSingleHostReverseProxy(target)
	origDirector := rp.Director
	rp.Director = func(req *http.Request) {
		origDirector(req)
		req.Host = target.Host
		// Rewrite Origin and Referer so qBittorrent's CSRF check matches the backend host
		if req.Header.Get("Origin") != "" {
			req.Header.Set("Origin", target.Scheme+"://"+target.Host)
		}
		if req.Header.Get("Referer") != "" {
			req.Header.Set("Referer", target.Scheme+"://"+target.Host+"/")
		}
		if req.URL.Path == "/" {
			req.Header.Del("Accept-Encoding")
		}
	}
	rp.ModifyResponse = func(res *http.Response) error {
		if res.Request == nil || res.Request.URL.Path != "/" || res.StatusCode != http.StatusOK {
			return nil
		}
		if !strings.Contains(strings.ToLower(res.Header.Get("Content-Type")), "text/html") {
			return nil
		}
		if res.Header.Get("Content-Encoding") != "" {
			return nil
		}
		body, err := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if err != nil {
			return err
		}
		bar := []byte(strings.Replace(portalTopBarHTML, "{{BRAND}}", html.EscapeString(rt.brandText()), 1))
		idx := bytes.LastIndex(bytes.ToLower(body), []byte("</body>"))
		var updated []byte
		if idx >= 0 {
			updated = make([]byte, 0, len(body)+len(bar))
			updated = append(updated, body[:idx]...)
			updated = append(updated, bar...)
			updated = append(updated, body[idx:]...)
		} else {
			updated = append(body, bar...)
		}
		res.Body = io.NopCloser(bytes.NewReader(updated))
		res.ContentLength = int64(len(updated))
		res.Header.Set("Content-Length", strconv.Itoa(len(updated)))
		return nil
	}
	rp.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		http.Error(w, "qBittorrent backend unavailable: "+err.Error(), http.StatusBadGateway)
	}

	rt.mu.Lock()
	rt.proxies[rawURL] = rp
	rt.mu.Unlock()
	return rp, nil
}
