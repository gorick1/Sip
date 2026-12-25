package phones

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestJudgeUpload(t *testing.T) {
	div := func(s string) string { return `<div id="_RES_INFO_" style="display:none;">` + s + `</div>` }
	for body, want := range map[string]error{
		"":                         nil,
		"<html></html>":            nil,
		div(`{"status":"ok"}`):     nil,
		div(`{"status":"0"}`):      nil,
		div(`{"status":0}`):        nil,
		div(`{"result":true}`):     nil,
		div(`{"result":"reboot"}`): nil,
		div(`{"authstatus":"done","result":"success"}`): nil,
		div(`{"result":false}`):                         ErrRefused,
		div(`{"result":"failed"}`):                      ErrRefused,
		div(`{"status":"0","result":"false"}`):          ErrRefused,
		div(`{"result":"large"}`):                       ErrRefused,
		div(`{"result":"noparam"}`):                     ErrRefused,
		div(`{"authstatus":"none"}`):                    ErrNotSignedIn,
	} {
		if err := judgeUpload(body); !errors.Is(err, want) || (want == nil) != (err == nil) {
			t.Errorf("%s: %v, want %v", body, err, want)
		}
	}
}

// pointAtPhone answers uploads with verdict and shows cfg(n) on the nth read.
func pointAtPhone(t *testing.T, verdict string, cfg func(n int32) string) error {
	t.Helper()
	old := readBackWait
	readBackWait = time.Millisecond
	t.Cleanup(func() { readBackWait = old })
	var reads atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch q := r.URL.Query(); {
		case q.Get("p") == "upload":
			io.WriteString(w, `<div id="_RES_INFO_">`+verdict+`</div>`)
		case q.Get("q") == "exportcfgconfig":
			io.WriteString(w, "#!version:1.0.0.1\n"+cfg(reads.Add(1)))
		default:
			w.WriteHeader(http.StatusUnauthorized) // it won't fetch on request
		}
	}))
	defer srv.Close()
	d := newYealink(srv.URL)
	d.rsaN, d.rsaE, d.signedIn = testKey.N.Text(16), "010001", true
	return d.PointAt(context.Background(), Target{URL: "http://192.0.2.1:8088/", User: "pabcd1234", Pass: "x"})
}

func TestPointAtReadsBack(t *testing.T) {
	const newURL = "static.auto_provision.server.url = http://192.0.2.1:8088/\n"
	const oldURL = "static.auto_provision.server.url = http://old.example/\n"
	user := func(u string) string { return "static.auto_provision.server.username = " + u + "\n" }
	always := func(s string) func(int32) string { return func(int32) string { return s } }
	for name, c := range map[string]struct {
		cfg func(int32) string
		ok  bool
	}{
		"kept":            {always(newURL + user("pabcd1234")), true},
		"no last slash":   {always("static.auto_provision.server.url = http://192.0.2.1:8088\n"), true},
		"user hidden":     {always(newURL + user("******")), true},
		"user left out":   {always(newURL), true},
		"shown late":      {func(n int32) string { return map[bool]string{true: oldURL, false: newURL}[n < 3] }, true},
		"never kept":      {always(oldURL + user("pabcd1234")), false},
		"another's login": {always(newURL + user("someone")), false},
	} {
		if err := pointAtPhone(t, `{"status":"0"}`, c.cfg); (err == nil) != c.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := pointAtPhone(t, `{"result":"failed"}`, always(newURL)); !errors.Is(err, ErrRefused) {
		t.Errorf("a refusal was missed: %v", err)
	}
}
