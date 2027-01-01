package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

// 測試時會換掉
var (
	releaseAPI  = "https://api.github.com/repos/AndyHuang0212/vpn/releases/latest"
	releaseFile = "https://github.com/AndyHuang0212/vpn/releases/download/"
)

type release struct{ Version, URL, SHA256 string }

var versionRE = regexp.MustCompile(`^v?(\d{1,6})\.(\d{1,6})\.(\d{1,6})$`)

// newer 和 Android 的 Updater.newer 相同
func newer(latest, current string) bool {
	a, b := versionRE.FindStringSubmatch(latest), versionRE.FindStringSubmatch(current)
	if a == nil || b == nil {
		return false
	}
	for i := 1; i <= 3; i++ {
		x, _ := strconv.Atoi(a[i])
		y, _ := strconv.Atoi(b[i])
		if x != y {
			return x > y
		}
	}
	return false
}

func httpGet(ctx context.Context, url string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	r, err := (&http.Client{Transport: &http.Transport{DisableKeepAlives: true, Proxy: http.ProxyFromEnvironment}}).Do(req)
	if err != nil {
		return nil, errors.New("連不到 GitHub，請檢查網路")
	}
	if r.StatusCode != 200 {
		r.Body.Close()
		return nil, fmt.Errorf("GitHub 回應 %d，請稍後再試", r.StatusCode)
	}
	return r.Body, nil
}

// findUpdate 查 GitHub 的最新版；已經是最新版時回傳 nil
func findUpdate(current string) (*release, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	body, err := httpGet(ctx, releaseAPI)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	var v struct {
		Tag    string `json:"tag_name"`
		Assets []struct {
			Name   string `json:"name"`
			URL    string `json:"browser_download_url"`
			Digest string `json:"digest"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(body, 1<<20)).Decode(&v); err != nil {
		return nil, errors.New("看不懂 GitHub 的回應，請稍後再試")
	}
	if !newer(v.Tag, current) {
		return nil, nil
	}
	for _, a := range v.Assets {
		sum, ok := strings.CutPrefix(a.Digest, "sha256:")
		if a.Name == "VPN.exe" && ok && len(sum) == 64 && strings.HasPrefix(a.URL, releaseFile) {
			return &release{strings.TrimPrefix(v.Tag, "v"), a.URL, sum}, nil
		}
	}
	return nil, errors.New("新版的檔案還沒準備好，請稍後再試")
}

func updateDir() (string, error) {
	c, err := os.UserCacheDir()
	return filepath.Join(c, "VPN-update"), err
}

// download 下載並核對雜湊。回傳的檔案還開著而且不允許寫入或刪除，
// 關閉前其他程式換不掉它，才能放心用系統管理員權限執行
func (r *release) download(dir string) (*os.File, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	body, err := httpGet(ctx, r.URL)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	path := filepath.Join(dir, "VPN.exe")
	w, err := os.Create(path)
	if err != nil {
		return nil, err
	}
	_, err = io.Copy(w, io.LimitReader(body, 100<<20))
	if e := w.Close(); err == nil {
		err = e
	}
	if err != nil {
		return nil, errors.New("下載中斷，請再試一次")
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(h), path)
	sum := sha256.New()
	if _, err = io.Copy(sum, f); err == nil && !strings.EqualFold(hex.EncodeToString(sum.Sum(nil)), r.SHA256) {
		err = errors.New("下載的檔案不完整或被改過，沒有安裝。請再試一次")
	}
	if err != nil {
		f.Close()
		os.Remove(path)
		return nil, err
	}
	return f, nil
}

// update 下載新版、更新服務，再開啟新版的視窗；成功後呼叫端要結束這個程式
func update() error {
	r, err := findUpdate(version)
	if err != nil {
		return err
	}
	if r == nil {
		return errors.New("已經是最新版本")
	}
	dir, err := updateDir()
	if err != nil {
		return err
	}
	f, err := r.download(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := elevate(f.Name(), "install "+currentSID(), func() bool { v, err := serviceVersion(); return err == nil && v == r.Version }); err != nil {
		return err
	}
	return exec.Command(filepath.Join(installDir(), "VPN.exe"), "updated", strconv.Itoa(os.Getpid())).Start()
}

// afterUpdate 等舊版的視窗結束再開啟（同時只能有一個），並刪除下載的檔案
func afterUpdate(pid string) {
	if n, err := strconv.ParseUint(pid, 10, 32); err == nil {
		if h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(n)); err == nil {
			_, _ = windows.WaitForSingleObject(h, 15000)
			windows.CloseHandle(h)
		}
	}
	if dir, err := updateDir(); err == nil {
		go func() {
			for i := 0; i < 20 && os.RemoveAll(dir) != nil; i++ {
				time.Sleep(time.Second)
			}
		}()
	}
	runUI(true)
}
