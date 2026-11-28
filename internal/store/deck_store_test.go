package store

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/doug-martin/goqu/v9"
)

func TestDeckListSQLPagination(t *testing.T) {
	position := &DeckPosition{ID: 7, Name: "same", Time: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), Count: 60}
	for _, test := range []struct {
		order     string
		key       string
		ascending bool
	}{
		{"updated_desc", "d.updated_at", false},
		{"created_desc", "d.created_at", false},
		{"name_asc", "LOWER(d.name) COLLATE utf8mb4_bin", true},
		{"card_count_desc", "d.counted_total", false},
	} {
		t.Run(test.order, func(t *testing.T) {
			query, args, err := deckListPage(deckListBase("50%_="), test.order, position, 50).ToSQL()
			if err != nil {
				t.Fatal(err)
			}
			direction, comparison := "DESC", "<"
			if test.ascending {
				direction, comparison = "ASC", ">"
			}
			for _, fragment := range []string{
				"ORDER BY " + test.key + " " + direction + ", `d`.`id` ASC",
				test.key + " " + comparison + " ?",
				test.key + " = ?", "`d`.`id` > ?", "LIMIT ?", "ESCAPE '='",
			} {
				if !strings.Contains(query, fragment) {
					t.Fatalf("missing %q in %s", fragment, query)
				}
			}
			if args[len(args)-1] != int64(51) {
				t.Fatalf("lookahead limit: %#v", args)
			}
			if strings.Contains(query, "deck_card") || strings.Contains(query, "SUM(") {
				t.Fatalf("pagination must use saved statistics without aggregating entries: %s", query)
			}
		})
	}
	query, args, err := deckListBase("50%_=").Select(goqu.COUNT("*")).ToSQL()
	if err != nil || !reflect.DeepEqual(args, []any{"%50=%=_==%"}) || strings.Contains(query, "LIMIT") || strings.Contains(query, "deck_card") {
		t.Fatalf("unpaged total: %s %#v %v", query, args, err)
	}
	query, _, err = deckListPage(deckListBase(""), "updated_desc", nil, 50).ToSQL()
	if err != nil || strings.Contains(query, "WHERE") {
		t.Fatalf("first page has a boundary: %s %v", query, err)
	}
}

func TestDeckSearchPagesPrintingsForContainsExactAndEmptyQueries(t *testing.T) {
	for _, exact := range []bool{false, true} {
		query, args, err := deckSearchPrintings("50%_=", exact, &SearchPosition{PrintingUUID: "last"}, 10).ToSQL()
		if err != nil {
			t.Fatal(err)
		}
		want := []any{"", "%50=%=_==%", "last", int64(11)}
		fragment := "`p`.`printed_name` LIKE ? ESCAPE '='"
		if exact {
			want[1] = "50%_="
			fragment = "`p`.`printed_name` = ?"
		}
		if !strings.Contains(query, fragment) || !strings.Contains(query, "ORDER BY `p`.`uuid` ASC LIMIT ?") || !reflect.DeepEqual(args, want) {
			t.Fatalf("exact=%v SQL=%s args=%#v", exact, query, args)
		}
		for _, forbidden := range []string{"GROUP BY", "MIN(", "DISTINCT", "COUNT(", "card_translation"} {
			if strings.Contains(query, forbidden) {
				t.Fatalf("unnecessary candidate work: %s", query)
			}
		}
	}
	query, args, err := deckSearchPrintings("", false, nil, 10).ToSQL()
	if err != nil || strings.Contains(query, "printed_name") || strings.Contains(query, " > ") || !reflect.DeepEqual(args, []any{"", int64(11)}) {
		t.Fatalf("empty first page SQL=%s args=%#v error=%v", query, args, err)
	}
}
