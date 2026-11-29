package httpapi

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"mtgnissa/internal/model"
)

func TestSearchParametersRequireQueryAndRejectRepeatedScalars(t *testing.T) {
	for _, raw := range []string{"", "q=+", "q=%00", "q=a&q=b", "q=a&cursor=x&cursor=y", "q=a&cursor=%00"} {
		query, _ := url.ParseQuery(raw)
		if _, err := parseSearchParams(query); err == nil {
			t.Errorf("accepted invalid query %s", raw)
		}
	}
	if _, err := parseSearchParams(url.Values{"q": {strings.Repeat("妮", 513)}}); err == nil {
		t.Fatal("overlength query accepted")
	}
	params, err := parseSearchParams(url.Values{"q": {" c:r lang:ja "}})
	if err != nil || params.Query != " c:r lang:ja " {
		t.Fatalf("query text was rewritten before parsing: %#v error=%v", params, err)
	}
	if _, err := parseSearchParams(url.Values{"q": {string([]byte{0xff})}}); err == nil {
		t.Fatal("invalid UTF-8 accepted")
	}
}

func TestSearchDTOAndRouteWithoutSendingRequests(t *testing.T) {
	raw, err := json.Marshal(newSearchPage(model.SearchPage{Input: "function:tutor", Mode: "syntax", ExecutedQuery: `otag:"tutor"`}))
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`"items":[]`, `"next_cursor":null`, `"mode":"syntax"`, `"input":"function:tutor"`} {
		if !strings.Contains(string(raw), field) {
			t.Errorf("missing %s in %s", field, raw)
		}
	}
	if strings.Contains(string(raw), `"total"`) {
		t.Fatalf("search returned a full-result count: %s", raw)
	}
	router := New(Dependencies{})
	for _, route := range router.Routes() {
		if route.Method == "GET" && route.Path == "/api/v1/search" {
			return
		}
	}
	t.Fatal("global search route is missing")
}

func TestSearchItemsExposeOnlyEntryNameAndImages(t *testing.T) {
	front, back := "front.jpg", "back.jpg"
	page := newSearchPage(model.SearchPage{Items: []model.SearchCard{{
		PrintingUUID: "main-printing", DisplayName: "译名",
		Images: model.CardImages{FrontURLs: []string{front}, BackURLs: []string{back}},
	}}})
	raw, err := json.Marshal(page.Items[0])
	if err != nil {
		t.Fatal(err)
	}
	var item map[string]json.RawMessage
	if err := json.Unmarshal(raw, &item); err != nil {
		t.Fatal(err)
	}
	if len(item) != 3 || string(item["printing_uuid"]) != `"main-printing"` || string(item["display_name"]) != `"译名"` || !strings.Contains(string(item["images"]), `"has_distinct_back":true`) {
		t.Fatalf("search item contains extra metadata or loses images: %s", raw)
	}
}
