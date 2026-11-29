package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"mtgnissa/internal/model"
)

func TestDeckSaveRequiredFieldsStrictJSONAndQuantityBounds(t *testing.T) {
	valid := `{"name":"Empty","cover_oracle_id":null,"sections":[]}`
	var request deckSaveRequest
	if err := decodeCardRequest(strings.NewReader(valid), &request); err != nil {
		t.Fatal(err)
	}
	if parsed, err := parseDeckSave(request); err != nil || parsed.Name != "Empty" || parsed.CoverOracleID != nil || parsed.Sections == nil {
		t.Fatalf("empty save=%#v error=%v", parsed, err)
	}
	for _, raw := range []string{
		`{"name":"Test","sections":[]}`,
		`{"cover_oracle_id":null,"sections":[]}`,
		`{"name":"Test","cover_oracle_id":null}`,
		`{"name":"Test","cover_oracle_id":null,"sections":[{"type":"commander"}]}`,
		`{"name":"Test","cover_oracle_id":null,"sections":[{"type":"custom","cards":[]}]}`,
		`{"name":"Test","cover_oracle_id":null,"sections":[{"type":"mainboard","cards":[]},{"type":"mainboard","cards":[]}]}`,
	} {
		var request deckSaveRequest
		if err := decodeCardRequest(strings.NewReader(raw), &request); err != nil {
			t.Fatal(err)
		}
		if _, err := parseDeckSave(request); err == nil {
			t.Errorf("accepted missing or invalid save fields: %s", raw)
		}
	}
	for _, raw := range []string{
		`{"name":"Test","cover_oracle_id":null,"sections":[],"oracle_id":"bad"}`,
		`{"name":"Test","cover_printing_uuid":null,"sections":[]}`,
		`{"name":"Test","cover_oracle_id":null,"sections":[{"type":"mainboard","cards":[{"printing_uuid":"00000000-0000-4000-8000-000000000001","quantity":1}]}]}`,
		valid + ` {}`,
		`{"name":1,"cover_oracle_id":null,"sections":[]}`,
		`{"name":"Test","cover_oracle_id":null,"sections":[{"type":"mainboard","cards":[{"oracle_id":"id","quantity":1.5}]}]}`,
	} {
		var request deckSaveRequest
		if err := decodeCardRequest(strings.NewReader(raw), &request); err == nil {
			t.Errorf("accepted invalid JSON structure: %s", raw)
		}
	}
	for _, quantity := range []int64{-1, 0, 1, 4294967295, 4294967296} {
		raw := fmt.Sprintf(`{"name":"Test","cover_oracle_id":null,"sections":[{"type":"mainboard","cards":[{"oracle_id":"00000000-0000-4000-8000-000000000001","quantity":%d}]}]}`, quantity)
		var request deckSaveRequest
		if err := decodeCardRequest(strings.NewReader(raw), &request); err != nil {
			t.Fatal(err)
		}
		_, err := parseDeckSave(request)
		if (err == nil) != (quantity >= 1 && quantity <= 4294967295) {
			t.Errorf("quantity %d validation=%v", quantity, err)
		}
	}
}

func TestDeckQueryIDsContextBatchesAndBodylessActions(t *testing.T) {
	for _, raw := range []string{"0", "-1", "+1", "1.1", "18446744073709551616", "123456789012345678901"} {
		if _, err := deckID(raw); err == nil {
			t.Errorf("accepted deck ID %s", raw)
		}
	}
	if _, err := deckID("18446744073709551615"); err != nil {
		t.Fatal(err)
	}
	params, err := parseDeckQuery(url.Values{})
	if err != nil || params.Sort != "updated_desc" {
		t.Fatalf("query defaults=%#v error=%v", params, err)
	}
	for _, raw := range []string{"q=a&q=b", "sort=name", "sort=name_asc&sort=updated_desc", "q=%00", "cursor=%00"} {
		query, _ := url.ParseQuery(raw)
		if _, err := parseDeckQuery(query); err == nil {
			t.Errorf("accepted query %s", raw)
		}
	}
	ids := []string{"00000000-0000-4000-8000-000000000001"}
	var oldRequest deckContextsRequest
	if err := decodeCardRequest(strings.NewReader(`{"printing_uuids":["00000000-0000-4000-8000-000000000001"]}`), &oldRequest); err == nil {
		t.Fatal("context request accepted the removed printing identity field")
	}
	if parsed, err := parseDeckContextIDs(deckContextsRequest{OracleIDs: &ids}); err != nil || len(parsed) != 1 {
		t.Fatalf("context IDs=%v error=%v", parsed, err)
	}
	for _, ids := range [][]string{nil, {}, {"bad"}, {ids[0], ids[0]}, make([]string, 201)} {
		if _, err := parseDeckContextIDs(deckContextsRequest{OracleIDs: &ids}); err == nil {
			t.Errorf("accepted invalid context batch %v", ids)
		}
	}
	if noDeckBody(strings.NewReader(" \n")) != nil || noDeckBody(strings.NewReader("{}")) == nil {
		t.Fatal("bodyless action accepted JSON or rejected whitespace")
	}
}

func TestDeckDTOsKeepEmptyArraysNullsFixedKeysAndStringIDs(t *testing.T) {
	raw, err := json.Marshal(newDeckPage(model.DeckPage{}))
	if err != nil || string(raw) != `{"items":[],"total":0,"next_cursor":null}` {
		t.Fatalf("empty page=%s error=%v", raw, err)
	}
	raw, err = json.Marshal(newDeckPage(model.DeckPage{Items: []model.DeckListItem{{ID: 18446744073709551615}}}))
	if err != nil {
		t.Fatal(err)
	}
	for _, fragment := range []string{`"deck_id":"18446744073709551615"`, `"cover_card":null`, `"exception":null`, `"commander":0`, `"mainboard":0`, `"sideboard":0`, `"maybeboard":0`, `"W":0`, `"C":0`} {
		if !strings.Contains(string(raw), fragment) {
			t.Errorf("missing %s in %s", fragment, raw)
		}
	}
	oracle := "00000000-0000-4000-8000-000000000001"
	raw, err = json.Marshal(newDeckContext(model.DeckEditCardContext{Card: model.CardSummary{OracleID: &oracle}}))
	if err != nil {
		t.Fatal(err)
	}
	for _, fragment := range []string{`"oracle_id":"` + oracle + `"`, `"colors":[]`, `"produced_mana":[]`, `"type_groups":[]`, `"oracle_tags":[]`, `"faces":[]`} {
		if !strings.Contains(string(raw), fragment) {
			t.Errorf("missing %s in %s", fragment, raw)
		}
	}
	if strings.Contains(string(raw), `"all_decks_quantity"`) || strings.Contains(string(raw), `"exception"`) {
		t.Fatal("edit context included saved-state-only fields")
	}
	raw, err = json.Marshal(newParsedDeck(model.ParsedDeck{Sections: []model.ParsedDeckSection{
		{Type: "commander"},
		{Type: "mainboard", Cards: []model.ParsedDeckCard{{OracleID: oracle, Name: "Internal canonical name", Quantity: 2}}},
		{Type: "sideboard"},
		{Type: "maybeboard"},
	}}))
	wantParsed := fmt.Sprintf(`{"name":null,"sections":[{"type":"commander","cards":[]},{"type":"mainboard","cards":[{"oracle_id":"%s","quantity":2}]},{"type":"sideboard","cards":[]},{"type":"maybeboard","cards":[]}]}`, oracle)
	if err != nil || string(raw) != wantParsed {
		t.Fatalf("parse response must contain logical entries without display data: %s error=%v", raw, err)
	}
}

func TestDeckResponsesKeepEveryFaceWithoutFirstFaceSummaries(t *testing.T) {
	frontText, backText := "front text", "back text"
	flavorName := "Alternate Front"
	frontImage, backImage := "https://example.com/front.jpg", "https://example.com/back.jpg"
	faces := []model.CardFace{
		{FaceIndex: 0, Name: "Front", FlavorName: &flavorName, OracleText: &frontText, ImageURLs: []string{frontImage}},
		{FaceIndex: 1, Name: "Back", OracleText: &backText, ImageURLs: []string{backImage}},
	}
	oracle := "00000000-0000-4000-8000-000000000001"
	context := model.DeckEditCardContext{Card: model.CardSummary{OracleID: &oracle}, Faces: faces}
	detail := newDeckDetail(model.DeckDetail{Sections: []model.DeckSection{{Cards: []model.DeckCard{{Context: context}}}}})
	items := []any{
		newDeckContext(context),
		detail.Sections[0].Cards[0],
	}
	for _, item := range items {
		raw, err := json.Marshal(item)
		if err != nil {
			t.Fatal(err)
		}
		var decoded struct {
			Faces []cardFaceResponse `json:"faces"`
		}
		if err := json.Unmarshal(raw, &decoded); err != nil || len(decoded.Faces) != 2 ||
			decoded.Faces[1].Name != "Back" || decoded.Faces[1].OracleText == nil || *decoded.Faces[1].OracleText != backText ||
			len(decoded.Faces[1].ImageURLs) == 0 || decoded.Faces[1].ImageURLs[0] != backImage {
			t.Fatalf("incomplete face response: %s error=%v", raw, err)
		}
		if !reflect.DeepEqual(decoded.Faces, newCardDetail(model.CardDetail{Faces: faces}).Faces) {
			t.Fatalf("face schema differs from card detail: %s", raw)
		}
		if decoded.Faces[0].FlavorName == nil || *decoded.Faces[0].FlavorName != flavorName || decoded.Faces[1].FlavorName != nil {
			t.Fatalf("flavor names did not retain their face identities: %s", raw)
		}
		for _, field := range []string{`"translated_type_line"`, `"translated_oracle_text"`} {
			if strings.Contains(string(raw), field) {
				t.Fatalf("first-face summary remains: %s", raw)
			}
		}
	}
}

func TestDeckCandidatesContainOnlyListIdentityAndName(t *testing.T) {
	page := newDeckCandidates(model.DeckCandidatePage{Items: []model.DeckCandidate{{PrintingUUID: "printing", OracleID: "oracle", DisplayName: "Display name"}}})
	raw, err := json.Marshal(page.Items[0])
	if err != nil || string(raw) != `{"printing_uuid":"printing","oracle_id":"oracle","display_name":"Display name"}` {
		t.Fatalf("candidate response contains unexpected fields: %s error=%v", raw, err)
	}
	raw, err = json.Marshal(page)
	if err != nil || strings.Contains(string(raw), `"total"`) {
		t.Fatalf("candidate page returned a full-result count: %s error=%v", raw, err)
	}
}

func TestDeckRoutesRegisterElevenEndpointsWithoutRequests(t *testing.T) {
	router := New(Dependencies{})
	count := 0
	for _, route := range router.Routes() {
		if route.Path == "/api/v1/decks" || strings.HasPrefix(route.Path, "/api/v1/decks/") {
			count++
		}
	}
	if count != 11 {
		t.Fatalf("registered %d deck endpoints", count)
	}
}

func TestDeckCandidatePreviewRejectsInvalidRequestsBeforeReading(t *testing.T) {
	router := gin.New()
	router.GET("/api/v1/decks/cards/:printing_uuid/preview", rejectUnknownQueryParameters("base_image"), getDeckCandidatePreview(nil))
	for _, test := range []struct {
		path   string
		status int
	}{
		{"/api/v1/decks/cards/invalid/preview", http.StatusNotFound},
		{"/api/v1/decks/cards/00000000-0000-4000-8000-000000000001/preview?q=a", http.StatusBadRequest},
		{"/api/v1/decks/cards/00000000-0000-4000-8000-000000000001/preview?base_image=true&base_image=false", http.StatusBadRequest},
		{"/api/v1/decks/cards/00000000-0000-4000-8000-000000000001/preview?base_image=yes", http.StatusUnprocessableEntity},
		{"/api/v1/cards/00000000-0000-4000-8000-000000000001/image_preview", http.StatusNotFound},
	} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, test.path, nil))
		if response.Code != test.status {
			t.Fatalf("path=%s status=%d body=%s", test.path, response.Code, response.Body.String())
		}
	}
}
