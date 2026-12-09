package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestReadJSONFriendlyErrors(t *testing.T) {
	type body struct {
		Name  string   `json:"name"`
		Port  int      `json:"port"`
		Tags  []string `json:"tags"`
		Agree bool     `json:"agree"`
	}
	cases := map[string]string{
		``:                   "the request was empty",
		`{"name":`:           "the request isn't valid JSON",
		`{"name": 1}`:        "“name” should be text",
		`{"port": "x"}`:      "“port” should be a whole number",
		`{"tags": "x"}`:      "“tags” should be a list",
		`{"agree": "yes"}`:   "“agree” should be true or false",
		`{"nope": 1}`:        "unknown field nope",
		`{"name":"a"} {}`:    "extra data after the JSON",
		`{name: "unquoted"}`: "the request isn't valid JSON",
	}
	for in, want := range cases {
		r := httptest.NewRequest("POST", "/", strings.NewReader(in))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		var b body
		if readJSON(w, r, &b) {
			t.Errorf("%q: accepted", in)
			continue
		}
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), want) {
			t.Errorf("%q: %d %s, want %q", in, w.Code, w.Body.String(), want)
		}
	}
}
