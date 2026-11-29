package store

import (
	"bytes"
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/doug-martin/goqu/v9"
	"github.com/jmoiron/sqlx"

	"mtgnissa/internal/cardimage"
	"mtgnissa/internal/config"
	"mtgnissa/internal/model"
)

func TestDeckPrintingQueriesUseOrderedAppCandidatesAndLimitEachFallback(t *testing.T) {
	oracles := []string{"first", "second"}
	query, args, err := sqlx.In(deckPersonalPrintingsQuery, oracles, oracles)
	if err != nil || !reflect.DeepEqual(args, []any{"first", "second", "first", "second"}) {
		t.Fatalf("personal values were not bound: query=%s args=%v error=%v", query, args, err)
	}
	for _, fragment := range []string{"r.oracle_id,r.printing_uuid", "TRUE AS owned,c.created_at", "FALSE AS owned,w.created_at", "UNION ALL", "ORDER BY created_at DESC,printing_uuid ASC"} {
		if !strings.Contains(query, fragment) {
			t.Fatalf("personal candidates lost scope, source, or creation order: missing %q in %s", fragment, query)
		}
	}
	if strings.Count(query, "r.oracle_id IN (?, ?)") != 2 {
		t.Fatalf("personal candidates crossed requested Oracle scope: %s", query)
	}
	for _, forbidden := range []string{"mtgnissa_card", "released_at", "GROUP BY", "MIN(", "LIMIT", "first", "second"} {
		if strings.Contains(query, forbidden) {
			t.Fatalf("SQL selected a representative or read Card DB metadata: %s", query)
		}
	}
	query, args, err = sqlx.In(deckFallbackPrintingsQuery, []string{"first", "second"})
	if err != nil || !reflect.DeepEqual(args, []any{"first", "second"}) {
		t.Fatalf("fallback values were not bound: %s %v %v", query, args, err)
	}
	for _, fragment := range []string{
		"c.oracle_id=wanted.oracle_id AND c.face_index IN (-1,0)",
		"p.card_uuid=c.uuid", "LIMIT 1) AS printing_uuid",
		"SELECT DISTINCT oracle_id FROM mtgnissa_card WHERE oracle_id IN (?, ?)",
	} {
		if !strings.Contains(query, fragment) {
			t.Fatalf("fallback is not bounded per Oracle: missing %q in %s", fragment, query)
		}
	}
	for _, forbidden := range []string{"ORDER BY", "released_at", "oracle_text", "card_translation", "language_code", "first", "second"} {
		if strings.Contains(query, forbidden) {
			t.Fatalf("fallback reads or sorts unnecessary data: %s", query)
		}
	}
	tx := &CardTx{}
	fallback, err := tx.DeckFallbackPrintings(context.Background(), nil)
	if err != nil || fallback == nil || len(fallback) != 0 {
		t.Fatalf("empty fallback scope=%v error=%v", fallback, err)
	}
}

func TestPrintingReferenceCapturesQueryMetadata(t *testing.T) {
	now := time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)
	released := now.AddDate(-10, 0, 0)
	setReleased := released.AddDate(0, 0, -1)
	oracle := "00000000-0000-0000-0000-000000000001"
	card := model.CardSummary{PrintingUUID: "00000000-0000-0000-0000-000000000002", OracleID: &oracle,
		Name: "Query Name", DisplayName: "Display Name", CollectorNumber: "107a", CMC: 2.5, Colors: []string{"U", "G"}, Rarity: "rare",
		Set: model.SetRef{Code: "TEST", ReleasedAt: &setReleased}, Language: model.Language{Code: "en"}, ReleasedAt: &released}
	ref := newPrintingRef(card, now)
	if ref.PrintingUUID != card.PrintingUUID || ref.OracleID == nil || *ref.OracleID != oracle || ref.SetCode != "TEST" || ref.Lang != "en" || ref.Name != "Query Name" || ref.CollectorNumber != "107a" || len(ref.CollectorSortKey) == 0 || ref.ColorsMask != 18 || ref.CMC != 2.5 || ref.Rarity != "rare" || !ref.ReleasedAt.Equal(released) || !ref.SetReleasedAt.Equal(setReleased) || !ref.IsReal || !ref.CreatedAt.Equal(now) || !ref.LastVerifiedAt.Equal(now) {
		t.Fatalf("query metadata=%+v", ref)
	}
	ref = newPrintingRef(model.CardSummary{}, now)
	if ref.OracleID != nil || ref.ReleasedAt != nil || ref.SetReleasedAt != nil || ref.ColorsMask != 0 || ref.CollectorSortKey == nil || !ref.IsReal {
		t.Fatalf("nullable metadata=%+v", ref)
	}
}

func TestDeckCodeNameSQLMatchesIndexedNamesAndReturnsCanonicalNames(t *testing.T) {
	names := []string{"Sol Ring", "Fell the Profane", "Y'shtola, Night's Blessed", "%_=literal"}
	query, args, err := sqlx.In(deckNamesQuery, names, names)
	if err != nil {
		t.Fatal(err)
	}
	for _, fragment := range []string{
		"name AS matched_name,name AS canonical_name",
		"face_name AS matched_name,name AS canonical_name",
		"name IN (?, ?, ?, ?)",
		"face_name IN (?, ?, ?, ?)",
		"NULLIF(oracle_id,'') AS oracle_id",
	} {
		if !strings.Contains(query, fragment) {
			t.Fatalf("missing code name matching rule %q: %s", fragment, query)
		}
	}
	want := []any{"Sol Ring", "Fell the Profane", "Y'shtola, Night's Blessed", "%_=literal", "Sol Ring", "Fell the Profane", "Y'shtola, Night's Blessed", "%_=literal"}
	if !reflect.DeepEqual(args, want) || strings.Count(query, "face_index IN (-1,0)") != 2 || strings.Count(query, "UNION") != 1 || strings.Contains(query, "UNION ALL") {
		t.Fatalf("batch values, face scopes or deduplication changed: query=%s args=%v", query, args)
	}
	for _, fragment := range []string{"Sol Ring", "COALESCE", "LIKE", "LOWER(", "mtgnissa_card_printing", "card_translation", "flavor_name"} {
		if strings.Contains(query, fragment) {
			t.Fatalf("code matching interpolated names or changed indexed equality matching: %s", query)
		}
	}
}

func TestPrintingReferenceRefreshIsAtomicAndPreservesCreationTime(t *testing.T) {
	for _, field := range []string{"oracle_id", "set_code", "collector_number", "collector_sort_key", "lang", "name", "colors_mask", "cmc", "rarity", "released_at", "set_released_at", "last_verified_at"} {
		if !strings.Contains(refreshPrintingRefSQL, field+"=:"+field) {
			t.Fatalf("refresh does not update %s", field)
		}
	}
	if !strings.Contains(refreshPrintingRefSQL, "is_real=TRUE") || !strings.Contains(refreshPrintingRefSQL, "WHERE printing_uuid=:printing_uuid AND is_real=FALSE") || strings.Contains(refreshPrintingRefSQL, "created_at=") {
		t.Fatalf("invalid refresh scope: %s", refreshPrintingRefSQL)
	}
}

func TestCollectorSortKeyMatchesNaturalComparison(t *testing.T) {
	numbers := []string{"", "0", "00", "000a", "0a", "1", "01", "001", "1a", "1A", "1.2", "1.10", "2", "10", "107", "107a", "107b", "107A", "107†", "107★", "108", "A1", "A01", "A2", "A10", "A-2", "A-10", "(1)", "/1", ":1", "中1", "中2", "中10", "107a2", "107a10", strings.Repeat("9", 64)}
	for value := byte(0); value < 127; value++ {
		numbers = append(numbers, string([]byte{value}), "1"+string([]byte{value})+"02")
	}
	for _, a := range numbers {
		for _, b := range numbers {
			actual := bytes.Compare(collectorSortKey(a), collectorSortKey(b))
			expected := model.CompareCollectorNumbers(a, b)
			if actual != expected {
				t.Fatalf("%q vs %q: binary=%d natural=%d", a, b, actual, expected)
			}
		}
	}
	for _, number := range []string{strings.Repeat("1a", 32), strings.Repeat("1中", 32), strings.Repeat("1𐀀", 32)} {
		if len(collectorSortKey(number)) > 512 {
			t.Fatalf("64-character number exceeds key column: %q", number)
		}
	}
}

func TestPrintingIdentityIsIndependentOfImageFallback(t *testing.T) {
	id := "01234567-1234-1234-1234-123456789abc"
	rows := []faceRow{
		{UUID: "back-print", SourceID: id, ImageID: id, Index: 1, Name: "Front // Back", FaceName: "Back", DisplayName: "背", Layout: "transform", FaceCategory: "double_sided", LanguageCode: "ja"},
		{UUID: "front-print", SourceID: id, ImageID: id, Index: 0, Name: "Front // Back", FaceName: "Front", DisplayName: "正", Layout: "transform", FaceCategory: "double_sided", LanguageCode: "ja", Colors: 18},
	}
	card, faces := summarize(rows, cardimage.Builder{})
	if card.PrintingUUID != "front-print" || card.Language.Code != "ja" || len(faces) != 2 || faces[0].FaceIndex != 0 || faces[1].FaceIndex != 1 {
		t.Fatalf("identity or face order changed: %#v %#v", card, faces)
	}
	if len(card.Images.FrontURLs) == 0 || card.Images.FrontURLs[0] != "https://cards.scryfall.io/normal/front/0/1/"+id+".jpg" || len(card.Images.BackURLs) == 0 || len(faces[1].ImageURLs) == 0 {
		t.Fatalf("double-faced image resolution failed: %#v", card.Images)
	}
	if !reflect.DeepEqual(card.Colors, []string{"U", "G"}) {
		t.Fatalf("colors=%v", card.Colors)
	}
	rows[0].Layout, rows[0].FaceCategory = "split", "single_sided_multi_face"
	rows[1].Layout, rows[1].FaceCategory = "split", "single_sided_multi_face"
	card, faces = summarize(rows, cardimage.Builder{})
	if len(card.Images.BackURLs) != 0 || len(faces[1].ImageURLs) != 0 {
		t.Fatal("split card invented an independent back")
	}
}

func TestPrintingFacesRetainTheirOwnFlavorNames(t *testing.T) {
	flavor := "Alternate Front"
	_, faces := summarize([]faceRow{
		{Index: 1, Name: "Front // Back", FaceName: "Back"},
		{Index: 0, Name: "Front // Back", FaceName: "Front", FlavorName: &flavor},
	}, cardimage.Builder{})
	if len(faces) != 2 || faces[0].FlavorName == nil || *faces[0].FlavorName != flavor {
		t.Fatalf("main face flavor names were lost: %+v", faces)
	}
	if faces[1].FlavorName != nil {
		t.Fatalf("main flavor name leaked into another face: %+v", faces[1])
	}
}

func TestLanguagePrintingSQLRetainsFacesWithoutLanguageEntries(t *testing.T) {
	for _, query := range []string{summaryQuery, printingQuery} {
		query = strings.Join(strings.Fields(query), " ")
		for _, required := range []string{
			"p.uuid AS printing_uuid",
			"JOIN mtgnissa_card main ON main.uuid=p.card_uuid AND main.face_index IN (-1,0)",
			"JOIN mtgnissa_card c ON c.scryfall_id=main.scryfall_id",
			"LEFT JOIN mtgnissa_card_printing fp ON fp.card_uuid=c.uuid AND fp.language_code=p.language_code",
			"COALESCE(NULLIF(fp.scryfall_id, ''), c.scryfall_id) AS image_id",
			"l.code = p.language_code",
		} {
			if !strings.Contains(query, required) {
				t.Fatalf("missing identity/face expansion rule %q in %s", required, query)
			}
		}
		from := query[strings.LastIndex(query, "FROM mtgnissa_card_printing p"):]
		where := strings.Index(from, " WHERE ")
		if strings.Contains(query, "fp.uuid AS printing_uuid") || where >= 0 && strings.Contains(from[where:], "fp.language_code=") {
			t.Fatalf("optional face language became an identity or row filter: %s", query)
		}
	}
}

func TestMissingSecondaryLanguageKeepsCompleteFacesAndMainIdentity(t *testing.T) {
	sourceID := "01234567-1234-1234-1234-123456789abc"
	languageImageID := "abcdef01-1234-1234-1234-123456789abc"
	frontType, backType := "Sorcery", "Land — Forest"
	backText := "Base back-face text"
	rows := []faceRow{
		{UUID: "ja-main", SourceID: sourceID, ImageID: sourceID, Index: 1, Name: "Spell // Land", FaceName: "Land", DisplayName: "Land", Layout: "modal_dfc", FaceCategory: "double_sided", LanguageCode: "ja", TypeLine: &backType, Text: &backText},
		{UUID: "ja-main", SourceID: sourceID, ImageID: languageImageID, Index: 0, Name: "Spell // Land", FaceName: "Spell", DisplayName: "Spell", Layout: "modal_dfc", FaceCategory: "double_sided", LanguageCode: "ja", TypeLine: &frontType, CMC: 3, Colors: 2},
	}
	card, faces := summarize(rows, cardimage.Builder{})
	if card.PrintingUUID != "ja-main" || card.Language.Code != "ja" || len(faces) != 2 || card.DisplayName != "Spell // Land" || card.CMC != 3 || !reflect.DeepEqual(card.Colors, []string{"U"}) {
		t.Fatalf("main identity or complete summary lost: card=%+v faces=%+v", card, faces)
	}
	if faces[1].FaceIndex != 1 || faces[1].TypeLine == nil || *faces[1].TypeLine != backType || faces[1].OracleText == nil || *faces[1].OracleText != backText {
		t.Fatalf("base secondary-face attributes were dropped: %+v", faces[1])
	}
	if !reflect.DeepEqual(card.Images.FrontURLs, (cardimage.Builder{}).URLs("", languageImageID, "front")) || !reflect.DeepEqual(faces[1].ImageURLs, (cardimage.Builder{}).URLs("", sourceID, "back")) {
		t.Fatalf("language/base image fallback changed: card=%+v back=%+v", card.Images, faces[1])
	}
}

func TestGroupingKeepsLanguagesAndPrintingsSeparate(t *testing.T) {
	rows := []faceRow{{SourceID: "one", LanguageCode: "en", Index: 0}, {SourceID: "one", LanguageCode: "en", Index: 1}, {SourceID: "one", LanguageCode: "ja"}, {SourceID: "two", LanguageCode: "en"}}
	if len(groupFaces(rows)) != 3 {
		t.Fatal("different languages or printings merged")
	}
	items := []model.CardSummary{{PrintingUUID: "z", CollectorNumber: "10"}, {PrintingUUID: "b", CollectorNumber: "2"}, {PrintingUUID: "a", CollectorNumber: "2"}, {PrintingUUID: "c", CollectorNumber: "2a"}}
	sortSummaries(items)
	var ids []string
	for _, item := range items {
		ids = append(ids, item.PrintingUUID)
	}
	if !reflect.DeepEqual(ids, []string{"a", "b", "c", "z"}) {
		t.Fatalf("order=%v", ids)
	}
}

func TestGlobalSearchNumericFieldsExcludeNonnumericValuesWithoutRuntimeCasts(t *testing.T) {
	for _, field := range []string{"mv", "pow", "tou", "pt", "loy"} {
		for _, op := range []string{"=", "!=", ">", ">=", "<", "<="} {
			condition, err := searchCondition(model.SearchCondition{Field: field, Operator: op, Value: "2.5"})
			if err != nil {
				t.Fatal(err)
			}
			query, _, err := mysqlDialect.From(goqu.T("mtgnissa_card").As("f")).Where(condition).Prepared(true).ToSQL()
			if err != nil || strings.Contains(query, "CAST") || strings.Contains(query, "REGEXP") || field != "mv" && !strings.Contains(query, "_numeric`") {
				t.Fatalf("numeric condition=%s error=%v", query, err)
			}
		}
	}
	condition, err := searchCondition(model.SearchCondition{Field: "pow", Operator: ">", ValueField: "tou"})
	if err != nil {
		t.Fatal(err)
	}
	query, _, err := mysqlDialect.From("mtgnissa_card").Where(condition).Prepared(true).ToSQL()
	if err != nil || !strings.Contains(query, "`f`.`power_numeric` > `f`.`toughness_numeric`") {
		t.Fatalf("same-face comparison=%s error=%v", query, err)
	}
}

func TestGlobalSearchUsesExactKeywordsTagsSetNamesAndFixedIsTypes(t *testing.T) {
	for _, test := range []struct {
		Condition model.SearchCondition
		Fragment  string
	}{
		{model.SearchCondition{Field: "kw", Value: "flying"}, "scryfall_card_keyword"},
		{model.SearchCondition{Field: "otag", Value: `quoted " tag`}, "oracle_tag_mapping"},
		{model.SearchCondition{Field: "set", Value: "Kaladesh"}, "mtgnissa_set"},
		{model.SearchCondition{Field: "is", Value: "historic"}, "scryfall_card_type"},
		{model.SearchCondition{Field: "is", Value: "permanent"}, "scryfall_card_type"},
		{model.SearchCondition{Field: "r", Operator: ">", Value: "rare"}, "CASE"},
		{model.SearchCondition{Field: "c", Operator: "<=", ColorMask: 7}, "&"},
	} {
		condition, err := searchCondition(test.Condition)
		if err != nil {
			t.Fatal(err)
		}
		query, _, err := mysqlDialect.From("mtgnissa_card").Where(condition).Prepared(true).ToSQL()
		if err != nil || !strings.Contains(query, test.Fragment) {
			t.Fatalf("condition=%s error=%v", query, err)
		}
		if test.Condition.Field == "otag" && (strings.Contains(query, "LIKE") || strings.Contains(query, "weight") || strings.Contains(query, "aliases") || strings.Contains(query, "oracle_tag_relation")) {
			t.Fatalf("tag query exceeded exact label matching: %s", query)
		}
	}
}

func TestSetListScopeKeepsAllMatchesInOneQuery(t *testing.T) {
	for _, base := range []struct {
		query string
		args  []any
	}{
		{setPrintingsQuery, []any{"PLST", "en"}},
		{setFacesQuery, []any{"PLST"}},
	} {
		query, args, err := setListQuery(base.query, base.args, nil)
		if err != nil || query != base.query || !reflect.DeepEqual(args, base.args) {
			t.Fatalf("whole set scope: query=%s args=%v error=%v", query, args, err)
		}
		sources := make([]string, 600)
		for i := range sources {
			sources[i] = "matched-source"
		}
		query, args, err = setListQuery(base.query, base.args, sources)
		if err != nil || len(args) != len(base.args)+len(sources) || strings.Count(query, "?") != len(args) || !strings.Contains(query, " AND c.scryfall_id IN (") {
			t.Fatalf("matched scope: query=%s args=%d error=%v", query, len(args), err)
		}
		if strings.Contains(query, "matched-source") {
			t.Fatal("source identities were interpolated")
		}
	}
}

func TestSetSummariesRetainMainIdentityCompleteFacesAndImageFallback(t *testing.T) {
	source := "01234567-1234-1234-1234-123456789abc"
	image := "abcdef01-1234-1234-1234-123456789abc"
	set := setRow{Code: "TEST", Name: "Set", DisplayName: "Translated Set"}
	language := languageRow{Code: "ja", SortOrder: 3}
	front := faceRow{SourceID: source, Index: 0, Name: "Spell // Land", FaceName: "Spell", DisplayName: "Translated Spell", Layout: "modal_dfc", FaceCategory: "double_sided", Number: "2", CMC: 3, Colors: 2}
	back := front
	back.Index, back.FaceName, back.DisplayName, back.CMC, back.Colors = 1, "Land", "Translated Land", 0, 0
	faces := []setFaceRow{
		{faceRow: back, FaceUUID: "back"},
		{faceRow: faceRow{SourceID: "orphan", Index: 1}, FaceUUID: "orphan-back"},
		{faceRow: front, FaceUUID: "front"},
	}
	for _, test := range []struct {
		name        string
		mainImage   *string
		imageSource string
		printings   []setPrintingRow
	}{
		{"missing secondary", &image, image, nil},
		{"main null image", nil, source, []setPrintingRow{{UUID: "ja-back", FaceUUID: "back", ImageID: &image}}},
		{"main empty image", new(string), source, []setPrintingRow{{UUID: "ja-back", FaceUUID: "back", ImageID: &image}}},
		{"language image", &image, image, []setPrintingRow{{UUID: "ja-back", FaceUUID: "back", ImageID: &image}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			printings := append([]setPrintingRow{{UUID: "ja-front", FaceUUID: "front", ImageID: test.mainImage}, {UUID: "orphan-print", FaceUUID: "orphan-back"}}, test.printings...)
			items := setSummaries(faces, printings, set, language, cardimage.Builder{})
			if len(items) != 1 {
				t.Fatalf("main-face entry requirement changed: %+v", items)
			}
			card := items[0]
			if card.PrintingUUID != "ja-front" || card.CMC != 3 || !reflect.DeepEqual(card.Colors, []string{"U"}) || card.DisplayName != "Translated Spell // Translated Land" || card.Set.DisplayName != set.DisplayName || card.Language.Code != "ja" || card.Language.SortOrder != 3 || !reflect.DeepEqual(card.Images.FrontURLs, (cardimage.Builder{}).URLs("", test.imageSource, "front")) || !reflect.DeepEqual(card.Images.BackURLs, (cardimage.Builder{}).URLs("", test.imageSource, "back")) {
				t.Fatalf("summary or image fallback changed: %+v", card)
			}
		})
	}
	if items := setSummaries(faces, nil, set, language, cardimage.Builder{}); len(items) != 0 {
		t.Fatalf("unexpected language entries: %+v", items)
	}
}

func TestPrintingSearchCompilesNestedConditionsBeforePaging(t *testing.T) {
	name := &model.SearchExpression{Kind: "atom", Condition: model.SearchCondition{Field: "name", Value: "100%_=火"}}
	set := &model.SearchExpression{Kind: "atom", Condition: model.SearchCondition{Field: "set", Value: "PLST"}}
	color := &model.SearchExpression{Kind: "atom", Condition: model.SearchCondition{Field: "c", Operator: "=", ColorMask: 16}}
	tree := &model.SearchExpression{Kind: "and", Left: set, Right: &model.SearchExpression{Kind: "or", Left: name, Right: color}}
	predicate, err := searchPredicate(tree)
	if err != nil {
		t.Fatal(err)
	}
	query, args, err := searchPrintings(predicate, &SearchPosition{PrintingUUID: "last-match"}, 20).ToSQL()
	if err != nil {
		t.Fatal(err)
	}
	for _, fragment := range []string{
		"SELECT `p`.`uuid` FROM `mtgnissa_card_printing` AS `p`",
		"`f`.`uuid` = `p`.`card_uuid`",
		"`f`.`set_code` IN (SELECT",
		"`p`.`printed_name` LIKE ? ESCAPE '='",
		"`f`.`flavor_name` LIKE ? ESCAPE '='",
		" OR `f`.`colors_mask` = ?",
		"`p`.`uuid` > ?",
		"ORDER BY `p`.`uuid` ASC LIMIT ?",
	} {
		if !strings.Contains(query, fragment) {
			t.Fatalf("missing %q: %s", fragment, query)
		}
	}
	for _, forbidden := range []string{"GROUP BY", "DISTINCT", "UNION", "MIN(", "COUNT(", "candidate", "oracle_text", "card_translation", "100%_=火", "PLST"} {
		if strings.Contains(query, forbidden) {
			t.Fatalf("unexpected %q in candidate query: %s", forbidden, query)
		}
	}
	want := []any{"", "PLST", "PLST", "%100=%=_==火%", "%100=%=_==火%", int64(16), "last-match", int64(21)}
	if !reflect.DeepEqual(args, want) {
		t.Fatalf("bound predicate/cursor values=%#v want=%#v", args, want)
	}
}

func TestPrintingSearchKeepsAllAtomsOnTheCurrentFace(t *testing.T) {
	types := &model.SearchExpression{Kind: "and",
		Left:  &model.SearchExpression{Kind: "atom", Condition: model.SearchCondition{Field: "t", Value: "sorcery"}},
		Right: &model.SearchExpression{Kind: "atom", Condition: model.SearchCondition{Field: "t", Value: "land"}},
	}
	predicate, err := searchPredicate(types)
	if err != nil {
		t.Fatal(err)
	}
	query, _, err := searchPrintings(predicate, nil, 10).ToSQL()
	if err != nil || strings.Count(query, "`f`.`uuid` IN") != 2 || strings.Count(query, "mtgnissa_card` AS") != 1 || strings.Contains(query, "candidate") || strings.Contains(query, "`p`.`uuid` >") {
		t.Fatalf("face predicates crossed versions or first page has a cursor: %s error=%v", query, err)
	}
	for _, tree := range []*model.SearchExpression{nil, {Kind: "invalid"}, {Kind: "and", Left: types}, {Kind: "atom", Condition: model.SearchCondition{Field: "invalid"}}} {
		if _, err := searchPredicate(tree); err == nil {
			t.Fatalf("invalid expression accepted: %+v", tree)
		}
	}
}

func TestSearchHydrationPreservesMatchedOrderRepeatedEntriesAndFaceNames(t *testing.T) {
	ids, next := trimSearchPage([]string{"back-match", "front-match", "lookahead"}, 2)
	if next == nil || next.PrintingUUID != "front-match" || !reflect.DeepEqual(ids, []string{"back-match", "front-match"}) {
		t.Fatalf("page=%v next=%+v", ids, next)
	}
	imageID := "01234567-1234-1234-1234-123456789abc"
	oracle := "oracle"
	rows := []searchFaceRow{
		{MatchedUUID: "front-match", PrintingUUID: "main", Index: 1, DisplayName: "背", OracleID: &oracle, ImageID: imageID, Layout: "transform", FaceCategory: "double_sided"},
		{MatchedUUID: "back-match", PrintingUUID: "main", Index: 1, DisplayName: "背", OracleID: &oracle, ImageID: imageID, Layout: "transform", FaceCategory: "double_sided"},
		{MatchedUUID: "front-match", PrintingUUID: "main", Index: 0, DisplayName: "正", OracleID: &oracle, ImageID: imageID, Layout: "transform", FaceCategory: "double_sided"},
		{MatchedUUID: "back-match", PrintingUUID: "main", Index: 0, DisplayName: "正", OracleID: &oracle, ImageID: imageID, Layout: "transform", FaceCategory: "double_sided"},
	}
	cards, err := assembleSearchCards(ids, rows, cardimage.Builder{})
	if err != nil || len(cards) != 2 || cards[0].PrintingUUID != "main" || cards[0].DisplayName != "正 // 背" || !reflect.DeepEqual(cards[0], cards[1]) || !reflect.DeepEqual(cards[0].Images.BackURLs, (cardimage.Builder{}).URLs("", imageID, "back")) || !reflect.DeepEqual(cards[0].Images.FrontURLs, (cardimage.Builder{}).URLs("", imageID, "front")) || next.PrintingUUID == cards[1].PrintingUUID {
		t.Fatalf("mapped items or cursor changed: cards=%+v next=%+v error=%v", cards, next, err)
	}
	candidates, err := assembleDeckSearchCandidates(ids, rows)
	if err != nil || len(candidates) != 2 || candidates[0].DisplayName != "正 // 背" || candidates[0].OracleID != oracle || candidates[0] != candidates[1] {
		t.Fatalf("candidate faces were merged across matches: %+v error=%v", candidates, err)
	}
	ordered, err := assembleSearchCards([]string{"front-match", "other"}, append(rows, searchFaceRow{MatchedUUID: "other", PrintingUUID: "other-main", Index: -1, DisplayName: "另一张"}), cardimage.Builder{})
	if err != nil || len(ordered) != 2 || ordered[0].PrintingUUID != "main" || ordered[1].PrintingUUID != "other-main" {
		t.Fatalf("database row order leaked into page order: %+v error=%v", ordered, err)
	}
}

func TestSearchHydrationHandlesEmptyPagesMissingEntriesAndSharedImages(t *testing.T) {
	for _, ids := range [][]string{nil, {}, {"last"}, {"one", "two"}} {
		page, next := trimSearchPage(ids, 2)
		if next != nil || !reflect.DeepEqual(page, ids) {
			t.Fatalf("unexpected continuation: %v %+v", page, next)
		}
	}
	cards, err := assembleSearchCards(nil, nil, cardimage.Builder{})
	if err != nil || cards == nil || len(cards) != 0 {
		t.Fatalf("empty card page=%v error=%v", cards, err)
	}
	candidates, err := assembleDeckSearchCandidates(nil, nil)
	if err != nil || candidates == nil || len(candidates) != 0 {
		t.Fatalf("empty candidate page=%v error=%v", candidates, err)
	}
	for _, rows := range [][]searchFaceRow{nil, {{MatchedUUID: "back"}}} {
		if _, err := assembleSearchCards([]string{"back"}, rows, cardimage.Builder{}); err == nil {
			t.Fatal("missing main entry was accepted")
		}
		if _, err := assembleDeckSearchCandidates([]string{"back"}, rows); err == nil {
			t.Fatal("missing candidate entry was accepted")
		}
	}
	imageID := "01234567-1234-1234-1234-123456789abc"
	rows := []searchFaceRow{{MatchedUUID: "one", PrintingUUID: "main", Index: 0, DisplayName: "Name", ImageID: imageID, Layout: "split", FaceCategory: "single_sided_multi_face"}}
	cards, err = assembleSearchCards([]string{"one"}, rows, cardimage.Builder{})
	if err != nil || len(cards[0].Images.FrontURLs) == 0 || len(cards[0].Images.BackURLs) != 0 {
		t.Fatalf("shared-image printing invented a back: %+v error=%v", cards, err)
	}
	rows[0].ImageID = ""
	cards, err = assembleSearchCards([]string{"one"}, rows, cardimage.Builder{})
	if err != nil || len(cards[0].Images.FrontURLs) != 0 || len(cards[0].Images.BackURLs) != 0 {
		t.Fatalf("missing image should use the common placeholder: %+v error=%v", cards, err)
	}
	if _, err := assembleDeckSearchCandidates([]string{"one"}, rows); err == nil {
		t.Fatal("candidate without Oracle identity accepted")
	}
}

func TestSearchHydrationSQLIsPageBoundedAndReadsOnlyDisplayData(t *testing.T) {
	for _, query := range []string{searchCardsQuery, deckSearchCandidatesQuery} {
		statement, args, err := sqlx.In(query, []string{"back-match", "front-match"})
		if err != nil || !strings.Contains(statement, "WHERE hit.uuid IN (?, ?)") || !reflect.DeepEqual(args, []any{"back-match", "front-match"}) || !strings.Contains(statement, "p.language_code=hit.language_code") || !strings.Contains(statement, "main.face_index IN (-1,0)") || !strings.Contains(statement, "ct.card_id=c.uuid") {
			t.Fatalf("hydration lost its page/language/face scope: %s args=%v error=%v", statement, args, err)
		}
		for _, forbidden := range []string{"mtgnissa_set", "set_translation", "scryfall_language", "oracle_text", "printed_text", "flavor_text", "translated_text", "mana_cost", "colors_mask", "cmc", "rarity", "released_at", "collector_number"} {
			if strings.Contains(statement, forbidden) {
				t.Fatalf("display query reads unused %s: %s", forbidden, statement)
			}
		}
	}
	if !strings.Contains(searchCardsQuery, "main.scryfall_id AS source_id") || !strings.Contains(searchCardsQuery, "COALESCE(NULLIF(p.scryfall_id,''),main.scryfall_id)") || !strings.Contains(searchCardsQuery, "ly.face_category") || strings.Contains(deckSearchCandidatesQuery, "image_id") || strings.Contains(deckSearchCandidatesQuery, "scryfall_layout") {
		t.Fatal("image requirements leaked across the two search displays")
	}
}

func TestMTGCHCandidatesPreservePrintingAndFaceIdentity(t *testing.T) {
	const sourceID = "3e2c5a8f-c03a-40ab-8390-ff6b5b654717"
	const imageID = "01234567-1234-1234-1234-123456789abc"
	settings := config.CardImages{MTGCHEnabled: true}
	images := cardimage.New(settings)
	rows := []faceRow{
		{UUID: "ja-main", SourceID: sourceID, ImageID: imageID, Index: 0, LanguageCode: "ja", Layout: "transform", FaceCategory: "double_sided"},
		{UUID: "ja-main", SourceID: sourceID, ImageID: imageID, Index: 1, LanguageCode: "ja", Layout: "transform", FaceCategory: "double_sided"},
	}
	card, faces := summarize(rows, images)
	if card.PrintingUUID != "ja-main" || card.Language.Code != "ja" || len(faces) != 2 ||
		len(card.Images.FrontURLs) != 3 || len(card.Images.BackURLs) != 3 ||
		!reflect.DeepEqual(faces[1].ImageURLs, card.Images.BackURLs) {
		t.Fatalf("MTGCH changed printing identity or dropped a face: card=%+v faces=%+v", card, faces)
	}
	searchCards, err := assembleSearchCards([]string{"matched"}, []searchFaceRow{{
		MatchedUUID: "matched", PrintingUUID: "ja-main", SourceID: sourceID, ImageID: imageID,
		Layout: "transform", FaceCategory: "double_sided",
	}}, images)
	if err != nil || len(searchCards) != 1 || searchCards[0].PrintingUUID != card.PrintingUUID || !reflect.DeepEqual(searchCards[0].Images, card.Images) {
		t.Fatalf("search image candidates differ from printing summary: %+v error=%v", searchCards, err)
	}
}
