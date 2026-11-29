package decks

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"mtgnissa/internal/apperror"
	"mtgnissa/internal/model"
)

type printingReaderStub struct {
	fallback      map[string]model.DeckPrinting
	fallbackCalls [][]string
	fallbackErr   error
}

func (s *printingReaderStub) DeckFallbackPrintings(ctx context.Context, oracles []string) ([]model.DeckPrinting, error) {
	s.fallbackCalls = append(s.fallbackCalls, append([]string{}, oracles...))
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.fallbackErr != nil {
		return nil, s.fallbackErr
	}
	var result []model.DeckPrinting
	for _, oracle := range oracles {
		if row, ok := s.fallback[oracle]; ok {
			result = append(result, row)
		}
	}
	return result, nil
}

func TestDisplayPrintingsChoosesFirstOwnedOrWishlistCandidate(t *testing.T) {
	reader := &printingReaderStub{fallback: map[string]model.DeckPrinting{
		"fallback": {UUID: "arbitrary", OracleID: "fallback"},
	}}
	candidates := []model.DeckPersonalPrinting{
		{UUID: "newest-wish-for-owned", OracleID: "owned"},
		{UUID: "z-wish-new", OracleID: "wish"},
		{UUID: "z-owned-new", OracleID: "owned", Owned: true},
		{UUID: "a-wish-old", OracleID: "wish"},
		{UUID: "a-owned-old", OracleID: "owned", Owned: true},
		{UUID: "z-owned-new", OracleID: "owned"},
	}
	ids, err := selectDisplayPrintings(context.Background(), reader, []string{"fallback", "owned", "wish"}, candidates)
	if err != nil || !reflect.DeepEqual(ids, []string{"arbitrary", "z-owned-new", "z-wish-new"}) {
		t.Fatalf("creation order or source priority changed: ids=%v error=%v", ids, err)
	}
	if !reflect.DeepEqual(reader.fallbackCalls, [][]string{{"fallback"}}) {
		t.Fatalf("personal candidates triggered a Card DB selection query: %v", reader.fallbackCalls)
	}
}

func TestDisplayPrintingsKeepsSelectedUUIDAndRejectsMissingData(t *testing.T) {
	for _, owned := range []bool{false, true} {
		reader := &printingReaderStub{fallback: map[string]model.DeckPrinting{
			"oracle": {UUID: "replacement", OracleID: "oracle"},
		}}
		candidates := []model.DeckPersonalPrinting{
			{UUID: "selected", OracleID: "oracle", Owned: owned},
			{UUID: "other-personal", OracleID: "oracle", Owned: owned},
		}
		ids, err := selectDisplayPrintings(context.Background(), reader, []string{"oracle"}, candidates)
		if err != nil || !reflect.DeepEqual(ids, []string{"selected"}) || len(reader.fallbackCalls) != 0 {
			t.Fatalf("personal UUID was replaced: ids=%v error=%v fallback=%v", ids, err, reader.fallbackCalls)
		}
		if err := validateDeckPrinting(model.CardSummary{}, ids[0], "oracle"); err == nil {
			t.Fatal("missing selected printing was accepted")
		}
	}
}

func TestDeckPrintingValidationRequiresTheSelectedUUIDAndOracle(t *testing.T) {
	oracle, other := "oracle", "other"
	valid := model.CardSummary{PrintingUUID: "selected", OracleID: &oracle}
	if err := validateDeckPrinting(valid, "selected", oracle); err != nil {
		t.Fatal(err)
	}
	for _, card := range []model.CardSummary{
		{},
		{PrintingUUID: "other-printing", OracleID: &oracle},
		{PrintingUUID: "selected"},
		{PrintingUUID: "selected", OracleID: &other},
	} {
		if err := validateDeckPrinting(card, "selected", oracle); err == nil {
			t.Fatalf("missing or mismatched printing accepted: %+v", card)
		}
	}
}

func TestDisplayPrintingsSkipsEmptyScopeAndBatchesOnlyUnselectedOracles(t *testing.T) {
	ids, err := selectDisplayPrintings(context.Background(), nil, nil, []model.DeckPersonalPrinting{{UUID: "unused", OracleID: "unused", Owned: true}})
	if err != nil || ids == nil || len(ids) != 0 {
		t.Fatalf("empty scope=%v error=%v", ids, err)
	}
	for _, personal := range []bool{false, true} {
		reader := &printingReaderStub{fallback: map[string]model.DeckPrinting{}}
		var oracles, want []string
		var candidates []model.DeckPersonalPrinting
		for i := 0; i < 501; i++ {
			oracle, printing := fmt.Sprintf("oracle-%03d", i), fmt.Sprintf("printing-%03d", i)
			oracles, want = append(oracles, oracle), append(want, printing)
			if personal {
				candidates = append(candidates, model.DeckPersonalPrinting{UUID: printing, OracleID: oracle, Owned: true})
			} else {
				reader.fallback[oracle] = model.DeckPrinting{UUID: printing, OracleID: oracle}
			}
		}
		ids, err := selectDisplayPrintings(context.Background(), reader, oracles, candidates)
		if err != nil || !reflect.DeepEqual(ids, want) {
			t.Fatalf("personal=%v ids=%v error=%v", personal, ids, err)
		}
		if personal && len(reader.fallbackCalls) != 0 {
			t.Fatalf("personal selection queried Card DB: %v", reader.fallbackCalls)
		}
		if !personal && (len(reader.fallbackCalls) != 2 || len(reader.fallbackCalls[0]) != 500 || len(reader.fallbackCalls[1]) != 1) {
			t.Fatalf("unselected Oracles were not batched: %v", reader.fallbackCalls)
		}
	}
}

func TestDisplayPrintingsPreservesReadFailuresCancellationAndMissingIdentity(t *testing.T) {
	failure := errors.New("read failed")
	if _, err := selectDisplayPrintings(context.Background(), &printingReaderStub{fallbackErr: failure}, []string{"oracle"}, nil); !errors.Is(err, failure) {
		t.Fatalf("read error lost: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := selectDisplayPrintings(ctx, &printingReaderStub{}, []string{"oracle"}, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("request cancellation lost: %v", err)
	}
	_, err := selectDisplayPrintings(context.Background(), &printingReaderStub{}, []string{"missing"}, nil)
	var missing *missingDeckOracleError
	if !errors.As(err, &missing) || missing.OracleID != "missing" {
		t.Fatalf("missing valid main entry accepted: %v", err)
	}
}

func TestDeckContextKeepsEveryFace(t *testing.T) {
	front, back := "front text", "back text"
	data := model.DeckCardData{Faces: []model.CardFace{
		{FaceIndex: 0, Name: "Front", OracleText: &front},
		{FaceIndex: 1, Name: "Back", OracleText: &back},
	}}
	context := editContext(data, model.DeckPersonal{}, nil, "oracle")
	if !reflect.DeepEqual(context.Faces, data.Faces) {
		t.Fatalf("incomplete deck faces: %+v", context.Faces)
	}
}

func TestStandardCodeFollowsColorWheelOrder(t *testing.T) {
	order := []string{
		"W", "U", "B", "R", "G",
		"WU", "UB", "BR", "RG", "GW", "WB", "UR", "BG", "RW", "GU",
		"WUB", "UBR", "BRG", "RGW", "GWU", "WBG", "URW", "BGU", "RWB", "GUR",
		"WUBR", "UBRG", "BRGW", "RGWU", "GWUB", "WUBRG", "C",
	}
	deck := model.SavedDeck{Name: "Color wheel"}
	data := make(map[string]model.DeckCardData)
	typeLine := "Creature"
	for i := len(order) - 1; i >= 0; i-- {
		name := order[i]
		colors := []string{}
		if name != "C" {
			for j := len(name) - 1; j >= 0; j-- {
				colors = append(colors, name[j:j+1])
			}
		}
		card := model.DeckCardData{Card: model.CardSummary{PrintingUUID: name, Name: name, CMC: 2, Colors: colors}, Faces: []model.CardFace{{TypeLine: &typeLine}}}
		data[name] = card
		deck.Cards = append(deck.Cards, model.SavedDeckCard{Section: "mainboard", OracleID: name, Name: name, Quantity: 1})
	}
	want := "About\nName Color wheel\n\nDeck\n1 " + strings.Join(order, "\n1 ")
	if actual := standardCode(deck, data); actual != want {
		t.Fatalf("standard code order:\n%s\nwant:\n%s", actual, want)
	}
	// Color order must remain below type and mana value, and above name/UUID ties.
	blue := data["U"]
	white := data["W"]
	blue.Card.CMC = 1
	if !codeCardLess(blue, white) {
		t.Fatal("color order overrode mana value")
	}
	artifact := "Artifact"
	blue.Card.CMC = 99
	blue.Faces[0].TypeLine = &artifact
	if !codeCardLess(blue, white) {
		t.Fatal("color order overrode type order")
	}
	tied := []model.DeckCardData{
		{Card: model.CardSummary{Name: "beta", PrintingUUID: "a"}},
		{Card: model.CardSummary{Name: "Alpha", PrintingUUID: "b"}},
		{Card: model.CardSummary{Name: "alpha", PrintingUUID: "a"}},
	}
	sort.Slice(tied, func(i, j int) bool {
		return codeCardLess(tied[i], tied[j])
	})
	if tied[0].Card.Name != "alpha" || tied[1].Card.Name != "Alpha" || tied[2].Card.Name != "beta" {
		t.Fatal("name or UUID tie order changed")
	}
}

func TestDeckNamesRejectInternalLineBreaksBeforeMutation(t *testing.T) {
	s := &Service{}
	for _, name := range []string{"A\nDeck\n1 Sol Ring", "A\rB", "A\r\nB", "A\vB", "A\fB", "A\u0085B", "A\u2028B", "A\u2029B"} {
		_, _, createErr := s.Create(context.Background(), name, "unused")
		_, saveErr := s.Save(context.Background(), 1, model.DeckSave{Name: name})
		for _, err := range []error{createErr, saveErr} {
			var appErr *apperror.Error
			if !errors.As(err, &appErr) || appErr.Code != apperror.CodeValidationFailed || len(appErr.Details) != 1 || appErr.Details[0].Field != "name" || appErr.Details[0].Reason != "must_not_contain_line_breaks" {
				t.Fatalf("name=%q error=%v", name, err)
			}
		}
		if _, err := normalizeName(copyName(name)); err == nil {
			t.Fatalf("copy accepted invalid historical name %q", name)
		}
	}
	for _, name := range []string{"  Normal Deck  ", "\r\nNormal Deck\r\n", `Literal\nName`} {
		actual, err := normalizeName(name)
		if err != nil || actual != strings.TrimSpace(name) {
			t.Fatalf("valid name=%q actual=%q error=%v", name, actual, err)
		}
	}
}

func TestSaveReferenceErrorsUseOriginalOracleAndCoverFields(t *testing.T) {
	cover := "COVER"
	input := model.DeckSave{CoverOracleID: &cover, Sections: []model.DeckSaveSection{{Type: "mainboard", Cards: []model.DeckSaveCard{{OracleID: "CARD", Quantity: 1}}}}}
	for _, test := range []struct {
		Oracle string
		Field  string
	}{
		{Oracle: "card", Field: "sections[0].cards[0].oracle_id"},
		{Oracle: "cover", Field: "cover_oracle_id"},
	} {
		err := saveReferenceError(&missingDeckOracleError{OracleID: test.Oracle}, input)
		var appErr *apperror.Error
		if !errors.As(err, &appErr) || appErr.Code != apperror.CodeCardReferenceInvalid || len(appErr.Details) != 1 || appErr.Details[0].Field != test.Field {
			t.Fatalf("reference error = %v", err)
		}
	}
}

func TestContextMissingOracleUsesOriginalArrayPosition(t *testing.T) {
	oracles := []string{"z-first", "a-missing", "b-missing"}
	_, err := selectDisplayPrintings(context.Background(), &printingReaderStub{fallback: map[string]model.DeckPrinting{oracles[0]: {UUID: "printing", OracleID: oracles[0]}}}, oracles, nil)
	var appErr *apperror.Error
	if !errors.As(contextReferenceError(err, oracles), &appErr) || appErr.Code != apperror.CodeCardReferenceInvalid || len(appErr.Details) != 1 || appErr.Details[0].Field != "oracle_ids[1]" {
		t.Fatalf("missing Oracle error = %v", appErr)
	}
	if !errors.As(contextReferenceError(errors.New("database unavailable"), oracles), &appErr) || appErr.Code != apperror.CodeDependencyUnavailable {
		t.Fatalf("dependency error lost: %v", appErr)
	}
}

func TestSaveMergesLogicalCardsAndValidatesCoverAndCommander(t *testing.T) {
	oracle, other := "oracle", "other"
	data := map[string]model.DeckCardData{
		oracle: {Card: model.CardSummary{OracleID: &oracle, Name: "Nissa"}, CommanderLeader: true},
		other:  {Card: model.CardSummary{OracleID: &other, Name: "Other"}},
	}
	cover := "ORACLE"
	input := model.DeckSave{Name: "Example", CoverOracleID: &cover, Sections: []model.DeckSaveSection{{Type: "commander", Cards: []model.DeckSaveCard{{OracleID: oracle, Quantity: 1}, {OracleID: "ORACLE", Quantity: 2}}}}}
	saved, err := normalizeSave(1, "Example", input, data)
	if err != nil || len(saved.Cards) != 1 || saved.Cards[0].Quantity != 3 || saved.Cards[0].Name != "Nissa" || saved.CoverOracleID == nil || *saved.CoverOracleID != oracle {
		t.Fatalf("merged=%#v error=%v", saved, err)
	}
	for _, test := range []struct {
		ID     string
		Code   apperror.Code
		Reason string
	}{
		{"missing", apperror.CodeCardReferenceInvalid, "card_reference_invalid"},
		{"other", apperror.CodeValidationFailed, "commander_card_not_eligible"},
	} {
		bad := model.DeckSave{Sections: []model.DeckSaveSection{{Type: "commander", Cards: []model.DeckSaveCard{{OracleID: test.ID, Quantity: 1}}}}}
		_, err := normalizeSave(1, "Example", bad, data)
		var appErr *apperror.Error
		if !errors.As(err, &appErr) || appErr.Code != test.Code || len(appErr.Details) != 1 || appErr.Details[0].Reason != test.Reason || appErr.Details[0].Field != "sections[0].cards[0].oracle_id" {
			t.Fatalf("%s error=%#v", test.ID, err)
		}
	}
	cover = "other"
	if _, err := normalizeSave(1, "Example", input, data); err == nil {
		t.Fatal("cover outside deck accepted")
	}
	cover = "missing"
	if _, err := normalizeSave(1, "Example", input, data); err == nil {
		t.Fatal("missing cover Oracle accepted")
	}
	input.CoverOracleID = nil
	input.Sections[0].Cards[0].Quantity = math.MaxUint32
	if _, err := normalizeSave(1, "Example", input, data); err == nil {
		t.Fatal("merged quantity overflow accepted")
	}
	if _, err := normalizeSave(1, "Empty", model.DeckSave{}, data); err != nil {
		t.Fatalf("empty commander or deck rejected: %v", err)
	}
}

func TestStatisticsRespectFacesAndMainMana(t *testing.T) {
	sorcery, land := "Sorcery", "Land — Forest"
	data := model.DeckCardData{Card: model.CardSummary{CMC: 3}, Faces: []model.CardFace{{TypeLine: &sorcery}, {TypeLine: &land}}, ProducedMana: []string{"G"}}
	stats := statistics(data)
	if !reflect.DeepEqual(stats.TypeGroups, []string{"land", "sorcery"}) || !stats.IsLand || stats.CanBeCommander || stats.ProducedMana[0] != "G" {
		t.Fatalf("multiface stats=%#v", stats)
	}
	for _, test := range []struct {
		Cost string
		Want bool
	}{{"{3}", false}, {"{X}", false}, {"{C}{C}", true}, {"{W/C}", true}, {"{2/W}", false}, {"{W/P}", false}} {
		if hasColorlessCost(&test.Cost) != test.Want {
			t.Errorf("colorless classification %s", test.Cost)
		}
	}
}

func TestCommanderEligibilityUsesDedicatedFlag(t *testing.T) {
	ordinary, legendary := "Creature — Human", "Legendary Creature — Human"
	for _, test := range []struct {
		Name  string
		Faces []model.CardFace
		Flag  bool
	}{
		{Name: "flag permits nonlegendary", Faces: []model.CardFace{{TypeLine: &ordinary}}, Flag: true},
		{Name: "flag rejects legendary", Faces: []model.CardFace{{TypeLine: &legendary}}, Flag: false},
		{Name: "missing type does not override flag", Flag: true},
		{Name: "secondary face cannot grant eligibility", Faces: []model.CardFace{{TypeLine: &ordinary}, {TypeLine: &legendary}}, Flag: false},
	} {
		t.Run(test.Name, func(t *testing.T) {
			oracle := "oracle"
			data := model.DeckCardData{Card: model.CardSummary{OracleID: &oracle, Name: "Example"}, Faces: test.Faces, CommanderLeader: test.Flag}
			if got := statistics(data).CanBeCommander; got != test.Flag {
				t.Fatalf("statistics commander eligibility = %v, want %v", got, test.Flag)
			}
			input := model.DeckSave{Sections: []model.DeckSaveSection{{Type: "commander", Cards: []model.DeckSaveCard{{OracleID: oracle, Quantity: 1}}}}}
			_, err := normalizeSave(1, "Example", input, map[string]model.DeckCardData{oracle: data})
			if test.Flag {
				if err != nil {
					t.Fatalf("eligible commander rejected: %v", err)
				}
				return
			}
			var appErr *apperror.Error
			if !errors.As(err, &appErr) || appErr.Code != apperror.CodeValidationFailed || len(appErr.Details) != 1 || appErr.Details[0].Reason != "commander_card_not_eligible" {
				t.Fatalf("ineligible commander error = %v", err)
			}
		})
	}
}

func TestSavedDeckTotalsExcludeMaybeboardAndKeepUsageBaselines(t *testing.T) {
	oracle := "oracle"
	cost := "{C}{C}"
	data := map[string]model.DeckCardData{oracle: {Card: model.CardSummary{PrintingUUID: "printing", OracleID: &oracle, ManaCost: &cost, Colors: []string{"W", "U"}}}}
	deck := model.SavedDeck{ID: 1, Name: "Test", Cards: []model.SavedDeckCard{{Section: "commander", OracleID: oracle, Quantity: 1}, {Section: "mainboard", OracleID: oracle, Quantity: 2}, {Section: "sideboard", OracleID: oracle, Quantity: 1}, {Section: "maybeboard", OracleID: oracle, Quantity: 99}}}
	personal := model.DeckPersonal{Owned: map[string]uint64{oracle: 4}, AllQuantity: map[string]uint64{oracle: 7}, UsingDecks: map[string]uint64{oracle: 2}}
	detail := buildDetail(deck, data, personal)
	if len(detail.Sections) != 4 || detail.Summary.CountedTotal != 4 || detail.Summary.CollectionRate != 1 || detail.Summary.DeckUsage.DistinctCards != 1 || detail.Summary.DeckUsage.MissingQuantity != 3 {
		t.Fatalf("summary=%#v", detail)
	}
	context := detail.Sections[0].Cards[0].Context
	if context.OtherDecksQuantity != 3 || context.OtherDecksCount != 1 || detail.Sections[3].Cards[0].Exception != nil {
		t.Fatalf("context=%#v", context)
	}
	deck.ListStatistics = calculateListStatistics(deck, data)
	list := buildListItem(deck, nil, personal)
	if list.CoverCard != nil || list.CountedTotal != 4 || list.SectionCounts["maybeboard"] != 99 || list.ColorDistribution["W"] != 3 || list.ColorDistribution["U"] != 3 || list.ColorDistribution["C"] != 3 {
		t.Fatalf("list statistics=%#v", list)
	}
	personal.Owned[oracle] = 2
	detail = buildDetail(deck, data, personal)
	if detail.Summary.CollectionRate != 0.5 || detail.Summary.Shortage.MissingQuantity != 2 || detail.Summary.DeckUsage.DistinctCards != 0 {
		t.Fatalf("shortage priority=%#v", detail.Summary)
	}
}

func TestDeckContextUsageBaselinesExcludeOnlyCountedCurrentCards(t *testing.T) {
	const oracle = "oracle"
	for _, test := range []struct {
		Name         string
		Cards        []model.SavedDeckCard
		AllQuantity  uint64
		UsingDecks   uint64
		WantQuantity uint64
		WantCount    uint64
	}{
		{Name: "only_current_deck", Cards: []model.SavedDeckCard{{Section: "mainboard", OracleID: oracle, Quantity: 2}}, AllQuantity: 2, UsingDecks: 1},
		{Name: "current_maybeboard_only", Cards: []model.SavedDeckCard{{Section: "maybeboard", OracleID: oracle, Quantity: 99}}, AllQuantity: 3, UsingDecks: 1, WantQuantity: 3, WantCount: 1},
		{Name: "not_in_current_deck", AllQuantity: 3, UsingDecks: 1, WantQuantity: 3, WantCount: 1},
		{Name: "unused_card"},
	} {
		t.Run(test.Name, func(t *testing.T) {
			personal := model.DeckPersonal{AllQuantity: map[string]uint64{oracle: test.AllQuantity}, UsingDecks: map[string]uint64{oracle: test.UsingDecks}}
			current := countedCards(model.SavedDeck{Cards: test.Cards})
			context := editContext(model.DeckCardData{}, personal, current, oracle)
			if context.OtherDecksQuantity != test.WantQuantity || context.OtherDecksCount != test.WantCount {
				t.Fatalf("other decks quantity=%d count=%d, want quantity=%d count=%d", context.OtherDecksQuantity, context.OtherDecksCount, test.WantQuantity, test.WantCount)
			}
		})
	}
}

func TestDeckListKeepsSavedStatisticsAndRefreshesPersonalExceptions(t *testing.T) {
	oracle := "oracle"
	deck := model.SavedDeck{CoverOracleID: &oracle,
		Cards:          []model.SavedDeckCard{{Section: "mainboard", OracleID: oracle, Quantity: 2}},
		ListStatistics: model.DeckListStatistics{MainboardCount: 2, CountedTotal: 2, ColorWCount: 2, ColorCCount: 2}}
	covers := map[string]model.CardSummary{oracle: {PrintingUUID: "selected-cover", OracleID: &oracle, Colors: []string{"U"}}}
	personal := model.DeckPersonal{Owned: map[string]uint64{oracle: 1}}
	item := buildListItem(deck, covers, personal)
	if item.CountedTotal != 2 || len(item.SectionCounts) != 4 || len(item.ColorDistribution) != 6 || item.ColorDistribution["W"] != 2 || item.ColorDistribution["U"] != 0 || item.ColorDistribution["C"] != 2 {
		t.Fatalf("list did not retain saved statistics: %+v", item)
	}
	if item.CoverCard == nil || item.CoverCard.PrintingUUID != "selected-cover" || item.Exception == nil || item.Exception.Type != "shortage" || item.Exception.MissingQuantity != 1 {
		t.Fatalf("live cover or shortage missing: %+v", item)
	}
	personal.Owned[oracle] = 2
	personal.AllQuantity = map[string]uint64{oracle: 3}
	personal.UsingDecks = map[string]uint64{oracle: 2}
	item = buildListItem(deck, covers, personal)
	if item.Exception == nil || item.Exception.Type != "deck_usage" || item.Exception.MissingQuantity != 1 || item.ColorDistribution["W"] != 2 {
		t.Fatalf("live usage changed saved statistics: %+v", item)
	}
}

func TestEmptyDeckStatisticsAndCoverScope(t *testing.T) {
	stats := calculateListStatistics(model.SavedDeck{}, nil)
	if stats != (model.DeckListStatistics{}) {
		t.Fatalf("empty deck statistics: %+v", stats)
	}
	item := buildListItem(model.SavedDeck{ListStatistics: stats}, nil, model.DeckPersonal{})
	if len(item.SectionCounts) != 4 || len(item.ColorDistribution) != 6 || item.Exception != nil || item.CoverCard != nil {
		t.Fatalf("empty list item: %+v", item)
	}
	a, b := "a", "b"
	decks := []model.SavedDeck{
		{Cards: []model.SavedDeckCard{{OracleID: "not-a-cover"}}},
		{CoverOracleID: &b}, {CoverOracleID: &a}, {CoverOracleID: &b},
	}
	if got := deckCoverOracles(decks); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("cover scope includes non-covers or duplicates: %v", got)
	}
	service := &Service{}
	if covers, err := service.listCovers(context.Background(), nil, nil); err != nil || len(covers) != 0 {
		t.Fatalf("coverless list must not access Card DB: %v %v", covers, err)
	}
}

func TestCodeParsingMetadataSectionsAnnotationsAndLimits(t *testing.T) {
	source := "About\r\nName  Example  \r\n\r\nDeck\r\n2 Sol Ring (CMM) 396 *F*\r\nSideboard\r\n1 Counterspell\r\nMaybeboard\r\n0 Invalid\r\nUnknown section"
	name, lines, issues := parseLines(source)
	if name == nil || *name != "Example" || len(lines) != 2 || lines[0].Name != "Sol Ring" || lines[0].Quantity != 2 || lines[1].Section != "sideboard" || len(issues) != 2 || issues[0].Line != 9 || issues[1].Line != 10 {
		t.Fatalf("name=%v lines=%#v issues=%#v", name, lines, issues)
	}
	_, lines, issues = parseLines("1 Sol Ring\n2 Counterspell")
	if len(issues) != 0 || len(lines) != 2 || lines[0].Section != "mainboard" {
		t.Fatal("plain list was not treated as mainboard")
	}
	name, _, issues = parseLines("About\nName " + strings.Repeat("名", 256) + "\nDeck\n1 Sol Ring")
	if name != nil || len(issues) != 0 {
		t.Fatal("invalid name prevented card parsing")
	}
	for _, source := range []string{" ", "Deck\x00", strings.Repeat("a", 768*1024+1), strings.Repeat("\n", 1000)} {
		if validateCode(source) == nil {
			t.Fatal("invalid code boundary accepted")
		}
	}
}

func TestCodeNamesResolveFullAndMainFaceNamesWithoutLosingCanonicalNames(t *testing.T) {
	source := "Deck\n1 Fell the Profane // Fell Mire (MH3) 244 *F*\n2 Fell the Profane\nSideboard\n1 FIRE//ICE\n1 Sol Ring 123"
	_, lines, issues := parseLines(source)
	if len(issues) != 0 || len(lines) != 4 {
		t.Fatalf("lines=%+v issues=%+v", lines, issues)
	}
	fell, fire, ring := "fell", "fire", "ring"
	resolved := []model.DeckName{
		{MatchedName: "Fell the Profane", Name: "Fell the Profane // Fell Mire", OracleID: &fell},
		{MatchedName: "Fell the Profane", Name: "Fell the Profane // Fell Mire", OracleID: &fell},
		{MatchedName: "Fire", Name: "Fire // Ice", OracleID: &fire},
		{MatchedName: "Sol Ring", Name: "Sol Ring", OracleID: &ring},
	}
	entries, entryLines, issues := resolveCodeLines(lines, resolved)
	if len(issues) != 0 || len(entries) != 4 || !reflect.DeepEqual(entryLines, lines) {
		t.Fatalf("entries=%+v lines=%+v issues=%+v", entries, entryLines, issues)
	}
	if entries[0].OracleID != fell || entries[1].OracleID != fell || entries[0].Name != resolved[0].Name || entries[1].Quantity != 2 || entries[2].Name != "Fire // Ice" || entries[2].Section != "sideboard" || entries[3].OracleID != ring {
		t.Fatalf("resolved names or section quantities changed: %+v", entries)
	}
	if lines[0].Name != "Fell the Profane // Fell Mire" || lines[3].FallbackName != "Sol Ring" {
		t.Fatalf("original name or collector fallback was lost: %+v", lines)
	}
}

func TestCodeNameFailuresKeepOriginalInputsAndOracleAmbiguity(t *testing.T) {
	_, lines, issues := parseLines("1 Missing // Back\n1 Shared // Back\n1 Unsupported\n1 Card 123")
	if len(issues) != 0 {
		t.Fatal(issues)
	}
	first, second, numbered := "first", "second", "numbered"
	resolved := []model.DeckName{
		{MatchedName: "Shared", Name: "Shared // Back", OracleID: &first},
		{MatchedName: "Shared", Name: "Shared // Other", OracleID: &second},
		{MatchedName: "Unsupported", Name: "Unsupported"},
		{MatchedName: "Card 123", Name: "Card 123", OracleID: &numbered},
		{MatchedName: "Card", Name: "Card", OracleID: &first},
	}
	entries, entryLines, issues := resolveCodeLines(lines, resolved)
	want := []apperror.Detail{
		{Line: 1, Input: "Missing // Back", Reason: "card_not_found"},
		{Line: 2, Input: "Shared // Back", Reason: "card_name_not_unique"},
		{Line: 3, Input: "Unsupported", Reason: "deck_card_not_supported"},
	}
	if !reflect.DeepEqual(issues, want) || len(entries) != 1 || entries[0].OracleID != numbered || len(entryLines) != 1 || entryLines[0].Line != 4 {
		t.Fatalf("entries=%+v lines=%+v issues=%+v", entries, entryLines, issues)
	}
	_, lines, issues = parseLines("1 // Back")
	if len(lines) != 0 || len(issues) != 1 || issues[0].Reason != "card_not_found" {
		t.Fatalf("empty main name accepted: lines=%+v issues=%+v", lines, issues)
	}
}

func TestCodeCommanderEligibilityUsesNameMatchFlagAndOriginalLine(t *testing.T) {
	_, lines, _ := parseLines("Commander\n1 Leader\nDeck\n2 Other")
	leader, other := "leader", "other"
	for _, eligible := range []bool{false, true} {
		entries, _, issues := resolveCodeLines(lines, []model.DeckName{
			{MatchedName: "Leader", Name: "Leader", OracleID: &leader, CommanderLeader: eligible},
			{MatchedName: "Other", Name: "Other", OracleID: &other},
		})
		if eligible {
			if len(issues) != 0 || len(entries) != 2 || entries[0].OracleID != leader {
				t.Fatalf("eligible logical card rejected: entries=%+v issues=%+v", entries, issues)
			}
		} else if len(entries) != 1 || !reflect.DeepEqual(issues, []apperror.Detail{{Line: 2, Reason: "commander_card_not_eligible", Input: "Leader"}}) {
			t.Fatalf("ineligible line lost: entries=%+v issues=%+v", entries, issues)
		}
	}
}

func TestStandardCodeNameFormatsRoundTripThroughImport(t *testing.T) {
	for _, test := range []struct {
		Layout string
		Name   string
		Export string
	}{
		{"normal", "Sol Ring", "Sol Ring"},
		{"split", "Fire // Ice", "Fire // Ice"},
		{"modal_dfc", "Fell the Profane // Fell Mire", "Fell the Profane"},
		{"transform", "Delver of Secrets // Insectile Aberration", "Delver of Secrets"},
		{"adventure", "Brazen Borrower // Petty Theft", "Brazen Borrower"},
		{"flip", "Bushi Tenderfoot // Kenzo the Hardhearted", "Bushi Tenderfoot"},
	} {
		t.Run(test.Layout, func(t *testing.T) {
			oracle := "oracle"
			deck := model.SavedDeck{Name: "Example", Cards: []model.SavedDeckCard{{Section: "mainboard", OracleID: oracle, Quantity: 2, Name: test.Name}}}
			data := map[string]model.DeckCardData{oracle: {Card: model.CardSummary{Name: test.Name, Layout: test.Layout}}}
			code := standardCode(deck, data)
			if code != "About\nName Example\n\nDeck\n2 "+test.Export {
				t.Fatalf("export=%q", code)
			}
			_, lines, issues := parseLines(code)
			if len(issues) != 0 || len(lines) != 1 {
				t.Fatalf("lines=%+v issues=%+v", lines, issues)
			}
			entries, _, issues := resolveCodeLines(lines, []model.DeckName{{MatchedName: codeMainName(test.Name), Name: test.Name, OracleID: &oracle}})
			if len(issues) != 0 || !reflect.DeepEqual(entries, deck.Cards) || data[oracle].Card.Name != test.Name {
				t.Fatalf("round trip changed logical identity or canonical name: entries=%+v issues=%+v", entries, issues)
			}
		})
	}
}

func TestNoopDefinitionStandardCodeAndUnicodeCopyName(t *testing.T) {
	oracle := "oracle"
	typeLine := "Artifact"
	card := model.SavedDeckCard{Section: "mainboard", OracleID: oracle, Quantity: 2, Name: "Sol Ring"}
	a := model.SavedDeck{Name: "Example", Cards: []model.SavedDeckCard{card}}
	b := a
	b.Cards = append([]model.SavedDeckCard{}, a.Cards...)
	b.Cards[0].Name = "Changed snapshot"
	if !sameDefinition(a, b) {
		t.Fatal("snapshot text caused a spurious save")
	}
	b.ListStatistics = model.DeckListStatistics{MainboardCount: 2, CountedTotal: 2, ColorUCount: 2}
	if !sameDefinition(a, b) {
		t.Fatal("derived statistics caused a spurious save")
	}
	b.Cards[0].Quantity++
	if sameDefinition(a, b) {
		t.Fatal("quantity change was treated as no-op")
	}
	code := standardCode(a, map[string]model.DeckCardData{oracle: {Card: model.CardSummary{Name: "Sol Ring"}, Faces: []model.CardFace{{TypeLine: &typeLine}}}})
	if code != "About\nName Example\n\nDeck\n2 Sol Ring" {
		t.Fatalf("standard code=%q", code)
	}
	name := copyName(strings.Repeat("妮", 255))
	if !utf8.ValidString(name) || utf8.RuneCountInString(name) != 255 || !strings.HasPrefix(name, "复制 ") {
		t.Fatalf("copy name=%q", name)
	}
}

func TestDeckSearchCursorsUseMatchedPrintingAndBindScope(t *testing.T) {
	matched := "00000000-0000-4000-8000-000000000003"
	fingerprint := cursorFingerprint("deck_cards", "name", "exact")
	cursor, err := encodeCursor("deck_cards", fingerprint, cursorPosition{PrintingUUID: matched})
	if err != nil {
		t.Fatal(err)
	}
	position, err := decodeCursor(cursor, fingerprint, "deck_cards")
	if err != nil || position.PrintingUUID != matched {
		t.Fatalf("matched printing boundary=%+v error=%v", position, err)
	}
	for _, fingerprint := range []string{
		cursorFingerprint("deck_cards", "name", "contains"),
		cursorFingerprint("deck_cards", "other", "exact"),
	} {
		if _, err := decodeCursor(cursor, fingerprint, "deck_cards"); err == nil {
			t.Fatal("candidate cursor accepted a changed mode or query")
		}
	}
	invalid, err := encodeCursor("deck_cards", fingerprint, cursorPosition{Name: "old name"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decodeCursor(invalid, fingerprint, "deck_cards"); err == nil {
		t.Fatal("candidate cursor accepted a missing printing UUID")
	}
}

func TestDeckCursorsBindScope(t *testing.T) {
	date := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	a := model.SavedDeck{ID: 2, Name: "Same", CreatedAt: date, UpdatedAt: date,
		ListStatistics: model.DeckListStatistics{CountedTotal: 75}}
	if position := deckPosition(a, "card_count_desc"); position.Count != 75 {
		t.Fatalf("cursor must use the saved count: %+v", position)
	}
	fingerprint := cursorFingerprint("decks", "name", "updated_desc")
	cursor, err := encodeCursor("decks", fingerprint, deckPosition(a, "updated_desc"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decodeCursor(cursor, fingerprint, "decks"); err != nil {
		t.Fatal(err)
	}
	if _, err := decodeCursor(cursor, cursorFingerprint("decks", "other", "updated_desc"), "decks"); err == nil {
		t.Fatal("cursor accepted a different query")
	}
	if _, err := decodeCursor(cursor, fingerprint, "deck_cards"); err == nil {
		t.Fatal("cursor accepted a different endpoint")
	}
	for _, query := range []string{"ab1", "妮1", "a妮"} {
		if suggestionEligible(query) {
			t.Errorf("short suggestion %q accepted", query)
		}
	}
	for _, query := range []string{"abc", "妮莎", "a妮b莎"} {
		if !suggestionEligible(query) {
			t.Errorf("eligible suggestion %q rejected", query)
		}
	}
}
