package main

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	qrcode "github.com/skip2/go-qrcode"
)

// 管理 API：只聽 VPN 內部的位址，沒連上 VPN 就連不到。
// WireGuard 保證來源 IP 就是那台裝置，再加上由預先共用金鑰算出的 token。
type API struct {
	st    Store
	apply func(*State) error
	stats func() (map[string]peerStat, error)
}

type deviceView struct {
	ID        int       `json:"id"`
	Name      string    `json:"name"`
	IP        string    `json:"ip"`
	Admin     bool      `json:"admin"`
	Enabled   bool      `json:"enabled"`
	Created   time.Time `json:"created"`
	Online    bool      `json:"online"`
	Handshake int64     `json:"handshake"`
	Download  int64     `json:"download"` // 從裝置看
	Upload    int64     `json:"upload"`
	Self      bool      `json:"self"`
}

type apiError struct {
	code int
	msg  string
}

func (e apiError) Error() string { return e.msg }

func reply(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, err error) {
	code := http.StatusBadRequest
	var ae apiError
	if errors.As(err, &ae) {
		code = ae.code
	} else if errors.Is(err, errNotFound) {
		code = http.StatusNotFound
	}
	reply(w, code, map[string]string{"error": err.Error()})
}

// caller 找出是哪一台裝置；瀏覽器發出的跨站請求（有 Origin）和不對的 Host 一律拒絕
func (a *API) caller(r *http.Request, s *State) (*Device, error) {
	denied := apiError{http.StatusForbidden, "沒有權限"}
	if r.Header.Get("Origin") != "" {
		return nil, denied
	}
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	ap, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil || host != s.ip4(1).String() {
		return nil, denied
	}
	tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	for _, d := range s.Devices {
		if d.Enabled && s.ip4(d.ID) == ap.Addr().Unmap() &&
			subtle.ConstantTimeCompare([]byte(tok), []byte(apiToken(d.PSK))) == 1 {
			return d, nil
		}
	}
	return nil, denied
}

func (a *API) view(s *State, d *Device, me *Device, st map[string]peerStat) deviceView {
	p := st[d.PublicKey]
	return deviceView{ID: d.ID, Name: d.Name, IP: s.ip4(d.ID).String(), Admin: d.Admin, Enabled: d.Enabled, Created: d.Created,
		Online: p.online(), Handshake: p.Handshake, Download: p.Tx, Upload: p.Rx, Self: me != nil && d.ID == me.ID}
}

type confView struct {
	Device deviceView `json:"device"`
	File   string     `json:"file"`
	Conf   string     `json:"conf"`
	QR     []byte     `json:"qr"` // PNG（JSON 裡是 base64）
}

func (a *API) confView(s *State, d, me *Device, priv string) (confView, error) {
	conf := s.clientConf(d, priv)
	png, err := qrcode.Encode(conf, qrcode.Low, 640)
	return confView{Device: a.view(s, d, me, nil), File: confFile(d), Conf: conf, QR: png}, err
}

func (a *API) handler() http.Handler {
	mux := http.NewServeMux()
	// admin = 只有管理員裝置能用
	handle := func(pattern string, admin bool, fn func(r *http.Request, s *State, me *Device) (any, error)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			r.Body = http.MaxBytesReader(w, r.Body, 4096)
			s, err := a.st.load()
			if err != nil {
				log.Print(err)
				fail(w, apiError{http.StatusInternalServerError, "讀不到伺服器設定"})
				return
			}
			me, err := a.caller(r, s)
			if err == nil && admin && !me.Admin {
				err = apiError{http.StatusForbidden, "這台裝置不是管理員"}
			}
			if err != nil {
				fail(w, err)
				return
			}
			v, err := fn(r, s, me)
			if err != nil {
				fail(w, err)
				return
			}
			reply(w, http.StatusOK, v)
		})
	}
	handle("GET /api/me", false, func(r *http.Request, s *State, me *Device) (any, error) {
		return map[string]any{"name": me.Name, "admin": me.Admin, "location": s.Location, "version": version}, nil
	})
	handle("GET /api/devices", true, func(r *http.Request, s *State, me *Device) (any, error) {
		st, err := a.stats()
		if err != nil {
			return nil, err
		}
		res := []deviceView{}
		for _, d := range s.Devices {
			res = append(res, a.view(s, d, me, st))
		}
		return res, nil
	})
	handle("POST /api/devices", true, func(r *http.Request, _ *State, me *Device) (any, error) {
		var in struct {
			Name  string `json:"name"`
			Admin bool   `json:"admin"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			return nil, errors.New("格式不對")
		}
		var v confView
		err := a.st.update(a.apply, func(s *State) error {
			d, priv, err := s.add(strings.TrimSpace(in.Name), in.Admin)
			if err == nil {
				v, err = a.confView(s, d, me, priv)
			}
			return err
		})
		if err == nil {
			log.Printf("%s 新增裝置 %s（管理員：%v）", me.Name, v.Device.Name, in.Admin)
		}
		return v, err
	})
	// 修改一台裝置；自己這台不能停用、刪除、取消管理員，免得把自己鎖在外面
	change := func(what string, protectSelf bool, fn func(s *State, d *Device, r *http.Request) (string, error)) func(*http.Request, *State, *Device) (any, error) {
		return func(r *http.Request, _ *State, me *Device) (any, error) {
			id, _ := strconv.Atoi(r.PathValue("id"))
			var v any = map[string]bool{"ok": true}
			err := a.st.update(a.apply, func(s *State) error {
				d := s.byID(id)
				if d == nil {
					return errNotFound
				}
				if protectSelf && id == me.ID {
					return errors.New("不能對正在使用的這台裝置" + what)
				}
				priv, err := fn(s, d, r)
				if err != nil {
					return err
				}
				log.Printf("%s 對裝置 %s %s", me.Name, d.Name, what)
				if priv != "" {
					v, err = a.confView(s, d, me, priv)
				}
				return err
			})
			return v, err
		}
	}
	handle("DELETE /api/devices/{id}", true, change("刪除", true, func(s *State, d *Device, _ *http.Request) (string, error) {
		s.remove(d)
		return "", nil
	}))
	handle("POST /api/devices/{id}/rekey", true, change("重新產生設定", true, func(_ *State, d *Device, _ *http.Request) (string, error) {
		return d.rekey()
	}))
	handle("POST /api/devices/{id}/enabled", true, change("變更啟用狀態", true, func(_ *State, d *Device, r *http.Request) (string, error) {
		return "", json.NewDecoder(r.Body).Decode(&d.Enabled)
	}))
	handle("POST /api/devices/{id}/admin", true, change("變更管理員權限", true, func(_ *State, d *Device, r *http.Request) (string, error) {
		return "", json.NewDecoder(r.Body).Decode(&d.Admin)
	}))
	handle("POST /api/devices/{id}/name", true, change("改名", false, func(s *State, d *Device, r *http.Request) (string, error) {
		var name string
		if err := json.NewDecoder(r.Body).Decode(&name); err != nil {
			return "", errors.New("格式不對")
		}
		name = strings.TrimSpace(name)
		if err := s.checkName(name, d); err != nil {
			return "", err
		}
		d.Name = name
		return "", nil
	}))
	return mux
}

func serve(st Store) error {
	s, err := st.load()
	if err != nil {
		return err
	}
	a := &API{st: st, apply: applyWG, stats: peerStats}
	srv := &http.Server{
		Addr:              net.JoinHostPort(s.ip4(1).String(), strconv.Itoa(apiPort)),
		Handler:           a.handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      20 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    8 << 10,
	}
	log.Printf("VPN %s 已啟動：UDP %d，管理 API %s，裝置 %d 台", version, s.Port, srv.Addr, len(s.Devices))
	return srv.ListenAndServe()
}
