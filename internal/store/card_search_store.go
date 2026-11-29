package store

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/doug-martin/goqu/v9"
	"github.com/doug-martin/goqu/v9/exp"
	"github.com/jmoiron/sqlx"

	"mtgnissa/internal/cardimage"
	"mtgnissa/internal/model"
)

// SearchPosition records the last matched language-printing UUID before display mapping.
type SearchPosition struct {
	PrintingUUID string
}

type searchFaceRow struct {
	MatchedUUID  string  `db:"matched_printing_uuid"`
	PrintingUUID string  `db:"printing_uuid"`
	Index        int     `db:"face_index"`
	DisplayName  string  `db:"display_name"`
	OracleID     *string `db:"oracle_id"`
	SourceID     string  `db:"source_id"`
	ImageID      string  `db:"image_id"`
	Layout       string  `db:"layout"`
	FaceCategory string  `db:"face_category"`
}

const searchCardsQuery = `SELECT hit.uuid AS matched_printing_uuid,p.uuid AS printing_uuid,main.scryfall_id AS source_id,
 c.face_index,` + cardDisplayNameColumn + `,
 COALESCE(NULLIF(p.scryfall_id,''),main.scryfall_id) AS image_id,main.layout,ly.face_category
 FROM mtgnissa_card_printing hit
 JOIN mtgnissa_card matched ON matched.uuid=hit.card_uuid
 JOIN mtgnissa_card main ON main.scryfall_id=matched.scryfall_id AND main.face_index IN (-1,0)
 JOIN mtgnissa_card_printing p ON p.card_uuid=main.uuid AND p.language_code=hit.language_code
 JOIN mtgnissa_card c ON c.scryfall_id=main.scryfall_id
 JOIN scryfall_layout ly ON ly.code=main.layout
 LEFT JOIN card_translation ct ON ct.card_id=c.uuid
 WHERE hit.uuid IN (?) AND NULLIF(main.oracle_id,'') IS NOT NULL`

const deckSearchCandidatesQuery = `SELECT hit.uuid AS matched_printing_uuid,p.uuid AS printing_uuid,
 NULLIF(main.oracle_id,'') AS oracle_id,c.face_index,` + cardDisplayNameColumn + `
 FROM mtgnissa_card_printing hit
 JOIN mtgnissa_card matched ON matched.uuid=hit.card_uuid
 JOIN mtgnissa_card main ON main.scryfall_id=matched.scryfall_id AND main.face_index IN (-1,0)
 JOIN mtgnissa_card_printing p ON p.card_uuid=main.uuid AND p.language_code=hit.language_code
 JOIN mtgnissa_card c ON c.scryfall_id=main.scryfall_id
 LEFT JOIN card_translation ct ON ct.card_id=c.uuid
 WHERE hit.uuid IN (?)`

// Search filters individual language printings and hydrates only the current page.
func (s *CardStore) Search(ctx context.Context, query model.SearchQuery, position *SearchPosition, pageSize int) ([]model.SearchCard, *SearchPosition, error) {
	predicate, err := searchPredicate(query.Expression)
	if err != nil {
		return nil, nil, err
	}
	tx, err := s.db.BeginTxx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback()
	ids, next, err := readSearchPage(ctx, tx, searchPrintings(predicate, position, pageSize), pageSize)
	if err != nil {
		return nil, nil, err
	}
	items, err := readSearchCards(ctx, tx, ids, s.imageBuilder)
	if err != nil {
		return nil, nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, err
	}
	return items, next, nil
}

func searchPrintings(predicate exp.Expression, position *SearchPosition, pageSize int) *goqu.SelectDataset {
	dataset := mysqlDialect.From(goqu.T("mtgnissa_card_printing").As("p")).
		Join(goqu.T("mtgnissa_card").As("f"), goqu.On(goqu.I("f.uuid").Eq(goqu.I("p.card_uuid")))).
		Select(goqu.I("p.uuid")).
		Where(goqu.I("f.oracle_id").IsNotNull(), goqu.I("f.oracle_id").Neq(""))
	if predicate != nil {
		dataset = dataset.Where(predicate)
	}
	if position != nil {
		dataset = dataset.Where(goqu.I("p.uuid").Gt(position.PrintingUUID))
	}
	return dataset.Order(goqu.I("p.uuid").Asc()).Limit(uint(pageSize + 1)).Prepared(true)
}

func readSearchPage(ctx context.Context, tx *sqlx.Tx, dataset *goqu.SelectDataset, pageSize int) ([]string, *SearchPosition, error) {
	statement, args, err := dataset.ToSQL()
	if err != nil {
		return nil, nil, err
	}
	var ids []string
	if err := tx.SelectContext(ctx, &ids, statement, args...); err != nil {
		return nil, nil, err
	}
	ids, next := trimSearchPage(ids, pageSize)
	return ids, next, nil
}

func trimSearchPage(ids []string, pageSize int) ([]string, *SearchPosition) {
	if len(ids) <= pageSize {
		return ids, nil
	}
	ids = ids[:pageSize]
	// The display entry can change when a secondary face is mapped to its main face.
	return ids, &SearchPosition{PrintingUUID: ids[len(ids)-1]}
}

func searchCondition(c model.SearchCondition) (exp.Expression, error) {
	switch c.Field {
	case "c", "id":
		return searchColorCondition(c)
	case "mv", "pow", "tou", "pt", "loy":
		columns := map[string]string{"mv": "cmc", "pow": "power_numeric", "tou": "toughness_numeric", "pt": "pt_numeric", "loy": "loyalty_numeric"}
		left := goqu.I("f." + columns[c.Field])
		if c.ValueField != "" {
			right, ok := columns[c.ValueField]
			if !ok || c.ValueField == "mv" || c.ValueField == "pt" {
				return nil, fmt.Errorf("invalid numeric search operand")
			}
			return searchComparison(left, c.Operator, goqu.I("f."+right))
		}
		number, err := strconv.ParseFloat(c.Value, 64)
		if err != nil {
			return nil, err
		}
		return searchComparison(left, c.Operator, number)
	case "t":
		if c.Quoted {
			return goqu.L("? LIKE ? ESCAPE '='", goqu.I("f.type_line"), "%"+escapeLike(c.Value)+"%"), nil
		}
		types := mysqlDialect.From("scryfall_card_type").Select("card_uuid").Where(goqu.L("? LIKE ? ESCAPE '='", goqu.C("type_name"), escapeLike(c.Value)+"%"))
		return goqu.L("? IN ?", goqu.I("f.uuid"), types), nil
	case "kw":
		keywords := mysqlDialect.From("scryfall_card_keyword").Select("card_uuid").Where(goqu.C("keyword").Eq(c.Value))
		return goqu.L("? IN ?", goqu.I("f.uuid"), keywords), nil
	case "set":
		sets := mysqlDialect.From("mtgnissa_set").Select("code").Where(goqu.Or(goqu.C("code").Eq(c.Value), goqu.C("name").Eq(c.Value)))
		return goqu.L("? IN ?", goqu.I("f.set_code"), sets), nil
	case "otag":
		tags := mysqlDialect.From(goqu.T("oracle_tag_mapping").As("tagging")).
			Join(goqu.T("oracle_tag").As("tag"), goqu.On(goqu.I("tag.tag_id").Eq(goqu.I("tagging.tag_id")))).
			Select(goqu.I("tagging.oracle_id")).Where(goqu.I("tag.label").Eq(c.Value))
		return goqu.L("? IN ?", goqu.I("f.oracle_id"), tags), nil
	case "is":
		switch c.Value {
		case "split", "flip", "transform", "meld", "leveler":
			return goqu.I("f.layout").Eq(c.Value), nil
		case "spell", "permanent", "historic":
			kinds := map[string][]string{"spell": {"Instant", "Sorcery"}, "permanent": {"Artifact", "Battle", "Creature", "Enchantment", "Land", "Planeswalker"}, "historic": {"Artifact", "Legendary", "Saga"}}
			types := mysqlDialect.From("scryfall_card_type").Select("card_uuid").Where(goqu.C("type_name").In(stringsToInterfaces(kinds[c.Value])...))
			return goqu.L("? IN ?", goqu.I("f.uuid"), types), nil
		}
	case "r":
		ranks := map[string]int{"common": 0, "uncommon": 1, "rare": 2, "mythic": 3, "special": 4, "bonus": 5}
		rank, ok := ranks[c.Value]
		if !ok {
			return nil, fmt.Errorf("invalid search rarity")
		}
		order := goqu.Case()
		for _, rarity := range []string{"common", "uncommon", "rare", "mythic", "special", "bonus"} {
			order = order.When(goqu.I("f.rarity").Eq(rarity), ranks[rarity])
		}
		return searchComparison(order.Else(nil), c.Operator, rank)
	}
	return nil, fmt.Errorf("unsupported search condition %q", c.Field)
}

func searchColorCondition(c model.SearchCondition) (exp.Expression, error) {
	column := goqu.I("f.colors_mask")
	if c.Field == "id" {
		column = goqu.I("f.color_identity_mask")
	}
	if c.ColorCount != nil {
		return searchComparison(goqu.L("BIT_COUNT(?)", column), c.Operator, *c.ColorCount)
	}
	if c.Multicolor {
		op := c.Operator
		switch op {
		case "=":
			op = ">="
		case "!=":
			op = "<"
		}
		return searchComparison(goqu.L("BIT_COUNT(?)", column), op, 2)
	}
	mask := c.ColorMask
	switch c.Operator {
	case "=", "!=":
		return searchComparison(column, c.Operator, mask)
	case ">", ">=":
		contains := goqu.L("(? & ?) = ?", column, mask, mask)
		if c.Operator == ">" {
			return goqu.And(contains, column.Neq(mask)), nil
		}
		return contains, nil
	case "<", "<=":
		subset := goqu.L("(? & ?) = ?", column, mask, column)
		if c.Operator == "<" {
			return goqu.And(subset, column.Neq(mask)), nil
		}
		return subset, nil
	}
	return nil, fmt.Errorf("unsupported color comparison")
}

func searchComparison(left exp.Expression, op string, right any) (exp.Expression, error) {
	switch op {
	case "=", "!=", ">", ">=", "<", "<=":
		return goqu.L("? "+op+" ?", left, right), nil
	}
	return nil, fmt.Errorf("unsupported comparison %q", op)
}

func readSearchCards(ctx context.Context, tx *sqlx.Tx, ids []string, imageBuilder cardimage.Builder) ([]model.SearchCard, error) {
	var rows []searchFaceRow
	for start := 0; start < len(ids); start += 500 {
		statement, args, err := sqlx.In(searchCardsQuery, ids[start:min(start+500, len(ids))])
		if err != nil {
			return nil, err
		}
		var batch []searchFaceRow
		if err := tx.SelectContext(ctx, &batch, statement, args...); err != nil {
			return nil, err
		}
		rows = append(rows, batch...)
	}
	return assembleSearchCards(ids, rows, imageBuilder)
}

func assembleSearchCards(ids []string, rows []searchFaceRow, imageBuilder cardimage.Builder) ([]model.SearchCard, error) {
	groups := groupSearchFaces(rows)
	result := make([]model.SearchCard, 0, len(ids))
	for _, id := range ids {
		faces := groups[id]
		if len(faces) == 0 || faces[0].PrintingUUID == "" {
			return nil, fmt.Errorf("search printing %s has no main-face language entry", id)
		}
		name := searchDisplayName(faces)
		main := faces[0]
		images := model.CardImages{FrontURLs: imageBuilder.URLs(main.SourceID, main.ImageID, "front")}
		if distinctBack(faceRow{Layout: main.Layout, FaceCategory: main.FaceCategory}) {
			images.BackURLs = imageBuilder.URLs(main.SourceID, main.ImageID, "back")
		}
		result = append(result, model.SearchCard{PrintingUUID: main.PrintingUUID, DisplayName: name, Images: images})
	}
	return result, nil
}

func groupSearchFaces(rows []searchFaceRow) map[string][]searchFaceRow {
	groups := make(map[string][]searchFaceRow)
	for _, row := range rows {
		groups[row.MatchedUUID] = append(groups[row.MatchedUUID], row)
	}
	return groups
}

func searchDisplayName(faces []searchFaceRow) string {
	sort.Slice(faces, func(i, j int) bool {
		return faces[i].Index < faces[j].Index
	})
	names := make([]string, 0, len(faces))
	for _, face := range faces {
		names = append(names, face.DisplayName)
	}
	return strings.Join(names, " // ")
}

// DeckSearch pages matching language printings before reading candidate names.
func (s *CardStore) DeckSearch(ctx context.Context, query string, exact bool, position *SearchPosition, pageSize int) ([]model.DeckCandidate, *SearchPosition, error) {
	tx, err := s.db.BeginTxx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback()
	ids, next, err := readSearchPage(ctx, tx, deckSearchPrintings(query, exact, position, pageSize), pageSize)
	if err != nil {
		return nil, nil, err
	}
	items, err := readDeckSearchCandidates(ctx, tx, ids)
	if err != nil {
		return nil, nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, err
	}
	return items, next, nil
}

func deckSearchPrintings(query string, exact bool, position *SearchPosition, pageSize int) *goqu.SelectDataset {
	var predicate exp.Expression
	if query != "" {
		predicate = goqu.L("? LIKE ? ESCAPE '='", goqu.I("p.printed_name"), "%"+escapeLike(query)+"%")
		if exact {
			predicate = goqu.I("p.printed_name").Eq(query)
		}
	}
	return searchPrintings(predicate, position, pageSize)
}

func readDeckSearchCandidates(ctx context.Context, tx *sqlx.Tx, ids []string) ([]model.DeckCandidate, error) {
	var rows []searchFaceRow
	for start := 0; start < len(ids); start += 500 {
		statement, args, err := sqlx.In(deckSearchCandidatesQuery, ids[start:min(start+500, len(ids))])
		if err != nil {
			return nil, err
		}
		var batch []searchFaceRow
		if err := tx.SelectContext(ctx, &batch, statement, args...); err != nil {
			return nil, err
		}
		rows = append(rows, batch...)
	}
	return assembleDeckSearchCandidates(ids, rows)
}

func assembleDeckSearchCandidates(ids []string, rows []searchFaceRow) ([]model.DeckCandidate, error) {
	groups := groupSearchFaces(rows)
	result := make([]model.DeckCandidate, 0, len(ids))
	for _, id := range ids {
		faces := groups[id]
		if len(faces) == 0 || faces[0].PrintingUUID == "" {
			return nil, fmt.Errorf("deck search printing %s has no main-face language entry", id)
		}
		name := searchDisplayName(faces)
		main := faces[0]
		if main.OracleID == nil || *main.OracleID == "" {
			return nil, fmt.Errorf("deck search candidate identity is unavailable")
		}
		result = append(result, model.DeckCandidate{PrintingUUID: main.PrintingUUID, OracleID: *main.OracleID, DisplayName: name})
	}
	return result, nil
}

// DeckNameSuggestions returns at most five case-insensitively distinct printed names.
func (s *CardStore) DeckNameSuggestions(ctx context.Context, query string) ([]string, error) {
	var names []string
	err := s.db.SelectContext(ctx, &names, `SELECT CONVERT(MIN(BINARY p.printed_name) USING utf8mb4) AS name FROM mtgnissa_card_printing p
 JOIN mtgnissa_card c ON c.uuid=p.card_uuid WHERE NULLIF(c.oracle_id,'') IS NOT NULL AND TRIM(p.printed_name)<>''
 AND p.printed_name LIKE ? ESCAPE '=' GROUP BY LOWER(p.printed_name)
 ORDER BY LOWER(CONVERT(MIN(BINARY p.printed_name) USING utf8mb4)),MIN(BINARY p.printed_name) LIMIT 5`, escapeLike(query)+"%")
	if names == nil {
		names = []string{}
	}
	return names, err
}
