package main

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		latest, current string
		want            bool
	}{{"v1.3.0", "1.2.9", true}, {"v1.10.0", "1.9.0", true}, {"v2.0.0", "1.9.9", true}, {"v1.3.0", "1.3.0", false}, {"v1.2.9", "1.3.0", false}, {"beta", "1.3.0", false}, {"v1.4.0-rc1", "1.3.0", false}} {
		if newer(c.latest, c.current) != c.want {
			t.Errorf("%+v", c)
		}
	}
}

func TestUpdateDownload(t *testing.T) {
	sum, file := fmt.Sprintf("%x", sha256.Sum256([]byte("new"))), "new"
	s := httptest.NewServer(nil)
	defer s.Close()
	s.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/latest" {
			fmt.Fprintf(w, `{"tag_name":"v9.0.0","assets":[{"name":"VPN.apk"},{"name":"VPN.exe","browser_download_url":"%s/dl/VPN.exe","digest":"sha256:%s"}]}`, s.URL, sum)
			return
		}
		fmt.Fprint(w, file)
	})
	api, prefix := releaseAPI, releaseFile
	defer func() { releaseAPI, releaseFile = api, prefix }()
	releaseAPI, releaseFile = s.URL+"/latest", s.URL+"/dl/"

	if r, err := findUpdate("9.0.0"); r != nil || err != nil {
		t.Error("已經是最新版：", r, err)
	}
	r, err := findUpdate("1.0.0")
	if err != nil || r.Version != "9.0.0" {
		t.Fatal(r, err)
	}
	f, err := r.download(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if os.WriteFile(f.Name(), []byte("evil"), 0o600) == nil || os.Remove(f.Name()) == nil {
		t.Error("核對後的檔案不能被換掉")
	}
	f.Close()
	file = "evil"
	if _, err := r.download(t.TempDir()); err == nil {
		t.Error("雜湊不對要拒絕")
	}
	releaseFile = "https://github.com/"
	if _, err := findUpdate("1.0.0"); err == nil {
		t.Error("其他網址的檔案要拒絕")
	}
}
