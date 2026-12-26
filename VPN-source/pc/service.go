package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
)

const (
	serviceName = "VPNService"
	pipeName    = `\\.\pipe\VPNService`
)

// Config 存在 Program Files\VPN\data，只有系統和系統管理員讀得到（含私密金鑰）
type Config struct {
	Users    []string  `json:"users"` // 可以操作的 Windows 帳號（SID）
	Profile  *Profile  `json:"profile"`
	Settings Settings  `json:"settings"`
	WantUp   bool      `json:"wantUp"`
	BootTime time.Time `json:"bootTime"` // WantUp 是哪次開機設定的
}

func defaultConfig() *Config {
	return &Config{Settings: Settings{AutoConnect: false, KillSwitch: true, Bypass: []string{}, Apps: []string{}}}
}

func loadConfig(dir string) (*Config, error) {
	c := defaultConfig()
	b, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err == nil {
		err = json.Unmarshal(b, c)
	}
	return c, err
}

func (c *Config) save(dir string) error {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, "config.tmp")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, "config.json"))
}

func bootTime() time.Time { return time.Now().Add(-windows.DurationSinceBoot()).UTC() }

func sameBoot(t time.Time) bool { return time.Since(t) > 0 && bootTime().Sub(t).Abs() < time.Minute }

type Service struct {
	mu   sync.Mutex
	dir  string
	cfg  *Config
	eng  Engine
	http *http.Client
}

type request struct {
	Method string          `json:"method"`
	Args   json.RawMessage `json:"args"`
}

type response struct {
	OK    bool            `json:"ok"`
	Value json.RawMessage `json:"value,omitempty"`
	Error string          `json:"error,omitempty"`
}

type profileView struct {
	Name     string   `json:"name"`
	Endpoint string   `json:"endpoint"`
	Address4 string   `json:"address4"`
	Address6 string   `json:"address6"`
	DNS      []string `json:"dns"`
}

func viewProfile(p *Profile) *profileView {
	if p == nil {
		return nil
	}
	v := &profileView{Name: p.Name, Endpoint: fmt.Sprintf("%s:%d", p.Host, p.Port), Address4: p.addr(true).String(), DNS: []string{}}
	if a := p.addr(false); a.IsValid() {
		v.Address6 = a.String()
	}
	for _, d := range p.DNS {
		v.DNS = append(v.DNS, d.String())
	}
	return v
}

func (s *Service) handle(method string, args json.RawMessage) (any, error) {
	if method == "api" { // 可能要等網路，不佔用鎖
		s.mu.Lock()
		p := s.cfg.Profile
		s.mu.Unlock()
		return s.api(p, args)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch method {
	case "state":
		set := s.cfg.Settings
		set.Routes, set.Excluded = nil, nil
		return struct {
			status
			Version  string       `json:"version"`
			Profile  *profileView `json:"profile"`
			Settings Settings     `json:"settings"`
		}{s.eng.status(), version, viewProfile(s.cfg.Profile), set}, nil
	case "import":
		var in struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(args, &in); err != nil {
			return nil, err
		}
		p, err := parseConf(in.Text)
		if err != nil {
			return nil, err
		}
		s.eng.stop()
		s.cfg.Profile, s.cfg.WantUp = p, false
		s.cfg.Settings.Routes = nil // 介面會接著用新的位址重新計算
		return viewProfile(p), s.cfg.save(s.dir)
	case "saveSettings":
		in := defaultConfig().Settings
		if err := json.Unmarshal(args, &in); err != nil {
			return nil, err
		}
		if err := in.check(); err != nil {
			return nil, err
		}
		if in.Bypass == nil {
			in.Bypass = []string{}
		}
		if in.Apps == nil {
			in.Apps = []string{}
		}
		s.cfg.Settings = in
		if err := s.cfg.save(s.dir); err != nil {
			return nil, err
		}
		if s.eng.status().Status != "off" {
			s.eng.start(s.cfg.Profile, in)
		}
		return true, nil
	case "connect":
		return true, s.connect()
	case "disconnect":
		s.eng.stop()
		s.cfg.WantUp = false
		return true, s.cfg.save(s.dir)
	case "remove":
		s.eng.stop()
		s.cfg.Profile, s.cfg.WantUp = nil, false
		return true, s.cfg.save(s.dir)
	}
	return nil, errors.New("不認得的動作")
}

func (s *Service) connect() error {
	if s.cfg.Profile == nil {
		return errors.New("還沒匯入設定")
	}
	if len(s.cfg.Settings.Routes) == 0 {
		return errors.New("請先開啟 VPN 視窗完成設定")
	}
	s.cfg.WantUp, s.cfg.BootTime = true, bootTime()
	if err := s.cfg.save(s.dir); err != nil {
		return err
	}
	s.eng.start(s.cfg.Profile, s.cfg.Settings)
	return nil
}

// api 把管理請求轉給伺服器；token 只在服務裡計算，介面拿不到金鑰
func (s *Service) api(p *Profile, args json.RawMessage) (any, error) {
	var in struct{ Method, Path, Body string }
	if err := json.Unmarshal(args, &in); err != nil {
		return nil, err
	}
	if p == nil || s.eng.status().Status != "on" {
		return nil, errors.New("要先連上 VPN")
	}
	if !strings.HasPrefix(in.Path, "/api/") || strings.ContainsAny(in.Path, "?#%\\ ") || strings.Contains(in.Path, "..") {
		return nil, errors.New("路徑不對")
	}
	req, err := http.NewRequest(in.Method, "http://"+p.apiHost()+in.Path, strings.NewReader(in.Body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+p.apiToken())
	t := time.Now()
	r, err := s.http.Do(req)
	if err != nil {
		return nil, errors.New("連不到伺服器的管理功能")
	}
	defer r.Body.Close()
	b, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	return map[string]any{"status": r.StatusCode, "body": string(b), "ms": time.Since(t).Milliseconds()}, err
}

func (s *Service) serveConn(c net.Conn) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(30 * time.Second))
	line, err := bufio.NewReader(io.LimitReader(c, 1<<20)).ReadBytes('\n')
	if err != nil {
		return
	}
	var req request
	var res response
	v, err := any(nil), json.Unmarshal(line, &req)
	if err == nil {
		v, err = s.handle(req.Method, req.Args)
	}
	if err == nil {
		res.OK = true
		res.Value, err = json.Marshal(v)
	}
	if err != nil {
		res = response{Error: err.Error()}
	}
	b, _ := json.Marshal(res)
	_, _ = c.Write(append(b, '\n'))
}

func (s *Service) listen() (net.Listener, error) {
	sd := "D:P(A;;GA;;;SY)(A;;GA;;;BA)"
	for _, u := range s.cfg.Users {
		if _, err := windows.StringToSid(u); err == nil {
			sd += "(A;;0x12019b;;;" + u + ")" // 讀寫，但不能建立同名的管道冒充服務
		}
	}
	l, err := winio.ListenPipe(pipeName, &winio.PipeConfig{SecurityDescriptor: sd, InputBufferSize: 65536, OutputBufferSize: 65536})
	if err != nil {
		return nil, err
	}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go s.serveConn(c)
		}
	}()
	return l, nil
}

// Execute 是 Windows 服務的進入點
func (s *Service) Execute(_ []string, r <-chan svc.ChangeRequest, st chan<- svc.Status) (bool, uint32) {
	st <- svc.Status{State: svc.StartPending}
	l, err := s.listen()
	if err != nil {
		log.Print(err)
		return true, 1
	}
	s.mu.Lock()
	// 開機自動連線；服務異常結束後重開時，恢復成原本連線的狀態
	if s.cfg.Profile != nil && (s.cfg.Settings.AutoConnect || (s.cfg.WantUp && sameBoot(s.cfg.BootTime))) {
		if err := s.connect(); err != nil {
			log.Print(err)
		}
	}
	s.mu.Unlock()
	st <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	for c := range r {
		switch c.Cmd {
		case svc.Interrogate:
			st <- c.CurrentStatus
		case svc.Stop, svc.Shutdown:
			st <- svc.Status{State: svc.StopPending}
			l.Close()
			s.mu.Lock()
			s.eng.stop()
			s.mu.Unlock()
			return false, 0
		}
	}
	return false, 0
}

func runService() error {
	dir := dataDir()
	if f, err := openLog(filepath.Join(dir, "service.log")); err == nil {
		log.SetOutput(f)
	}
	cfg, err := loadConfig(dir)
	if err != nil {
		log.Printf("設定檔損壞，改用預設值：%v", err)
		cfg.Profile = nil
	}
	log.Printf("服務啟動，版本 %s", version)
	return svc.Run(serviceName, &Service{dir: dir, cfg: cfg, http: &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{Proxy: nil, IdleConnTimeout: 20 * time.Second}}})
}

// openLog 超過 1 MB 就換新檔，只留一份舊的
func openLog(path string) (*os.File, error) {
	if fi, err := os.Stat(path); err == nil && fi.Size() > 1<<20 {
		_ = os.Rename(path, path+".old")
	}
	return os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
}

// call 是介面、命令列呼叫服務用的
func call(method string, args any) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	c, err := winio.DialPipeContext(ctx, pipeName)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(30 * time.Second))
	a, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	b, _ := json.Marshal(request{method, a})
	if _, err := c.Write(append(b, '\n')); err != nil {
		return nil, err
	}
	line, err := bufio.NewReader(c).ReadBytes('\n')
	if err != nil {
		return nil, err
	}
	var r response
	if err := json.Unmarshal(line, &r); err != nil {
		return nil, err
	}
	if !r.OK {
		return nil, errors.New(r.Error)
	}
	return r.Value, nil
}
