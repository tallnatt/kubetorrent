package proxy

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
)

const portalNavBarHTML = `<div id="kt-portal-bar" style="position:fixed;bottom:14px;right:14px;z-index:99999;display:flex;gap:8px;align-items:center;background:rgba(15,23,42,0.92);color:#f8fafc;padding:6px 12px;border-radius:9999px;font-family:system-ui,-apple-system,sans-serif;font-size:12px;box-shadow:0 4px 12px rgba(0,0,0,0.25);border:1px solid rgba(255,255,255,0.12);"><a href="/account" style="color:#93c5fd;text-decoration:none;font-weight:500;">Account</a><span style="opacity:0.4;">|</span><a href="/logout" style="color:#fca5a5;text-decoration:none;font-weight:500;">Sign Out</a></div>`

type Router struct {
	mu      sync.RWMutex
	proxies map[string]*httputil.ReverseProxy
}

func NewRouter() *Router {
	return &Router{
		proxies: make(map[string]*httputil.ReverseProxy),
	}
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
		idx := bytes.LastIndex(bytes.ToLower(body), []byte("</body>"))
		var updated []byte
		if idx >= 0 {
			updated = make([]byte, 0, len(body)+len(portalNavBarHTML))
			updated = append(updated, body[:idx]...)
			updated = append(updated, portalNavBarHTML...)
			updated = append(updated, body[idx:]...)
		} else {
			updated = append(body, portalNavBarHTML...)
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
