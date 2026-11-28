package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/doug-martin/goqu/v9"
	"github.com/jmoiron/sqlx"

	"mtgnissa/internal/appdata"
	"mtgnissa/internal/apperror"
	"mtgnissa/internal/model"
)

// DeckTx queries saved decks within the caller's application snapshot.
type DeckTx struct {
	tx *sqlx.Tx
}

// DeckPosition identifies the compound boundary of a saved deck page.
type DeckPosition struct {
	ID    uint64
	Name  string
	Time  time.Time
	Count uint64
}

type deckUsageRow struct {
	ID       uint64 `db:"id"`
	Name     string `db:"name"`
	Quantity uint64 `db:"quantity"`
	Section  string `db:"section_type"`
}

type deckPersonalRow struct {
	OracleID string `db:"oracle_id"`
	Quantity uint64 `db:"quantity"`
	DeckID   uint64 `db:"deck_id"`
}

type deckPrintingCandidateRow struct {
	UUID      string    `db:"printing_uuid"`
	OracleID  string    `db:"oracle_id"`
	Owned     bool      `db:"owned"`
	CreatedAt time.Time `db:"created_at"`
}

const deckStatisticsColumns = "commander_count,mainboard_count,sideboard_count,maybeboard_count,counted_total,color_w_count,color_u_count,color_b_count,color_r_count,color_g_count,color_c_count"

const deckPersonalPrintingsQuery = `SELECT r.oracle_id,r.printing_uuid,TRUE AS owned,c.created_at
 FROM card_print_ref r JOIN collection_item c ON c.printing_uuid=r.printing_uuid
 WHERE r.oracle_id IN (?) AND (c.normal_quantity>0 OR c.foil_quantity>0)
 UNION ALL
 SELECT r.oracle_id,r.printing_uuid,FALSE AS owned,w.created_at
 FROM card_print_ref r JOIN wishlist_item w ON w.printing_uuid=r.printing_uuid
 WHERE r.oracle_id IN (?)
 ORDER BY created_at DESC,printing_uuid ASC`

// Identity reads only the saved deck ID and name without loading its definition.
func (s *DeckTx) Identity(ctx context.Context, id uint64) (model.DeckIdentity, error) {
	return s.identity(ctx, id, false)
}

// LockIdentity locks the saved deck and reads only its ID and name for a mutation.
func (s *DeckTx) LockIdentity(ctx context.Context, id uint64) (model.DeckIdentity, error) {
	return s.identity(ctx, id, true)
}

func (s *DeckTx) identity(ctx context.Context, id uint64, lock bool) (model.DeckIdentity, error) {
	query := "SELECT id,name FROM deck WHERE id=?"
	if lock {
		query += " FOR UPDATE"
	}
	var row model.DeckIdentity
	err := s.tx.GetContext(ctx, &row, query, id)
	if errors.Is(err, sql.ErrNoRows) {
		return model.DeckIdentity{}, apperror.New(apperror.CodeDeckNotFound, "deck not found")
	}
	return row, err
}

// CountedCards reads per-Oracle quantities for the counted sections of one deck.
func (s *DeckTx) CountedCards(ctx context.Context, id uint64) (map[string]uint64, error) {
	var rows []deckPersonalRow
	if err := s.tx.SelectContext(ctx, &rows, `SELECT oracle_id,SUM(quantity) AS quantity FROM deck_card
 WHERE deck_id=? AND section_type IN ('commander','mainboard','sideboard') GROUP BY oracle_id`, id); err != nil {
		return nil, err
	}
	result := make(map[string]uint64, len(rows))
	for _, row := range rows {
		result[row.OracleID] = row.Quantity
	}
	return result, nil
}

// Get reads a saved definition and optionally locks its parent row for a mutation.
func (s *DeckTx) Get(ctx context.Context, id uint64, lock bool) (model.SavedDeck, error) {
	query := "SELECT id,name,source_text,cover_oracle_id,created_at,updated_at," + deckStatisticsColumns + " FROM deck WHERE id=?"
	if lock {
		query += " FOR UPDATE"
	}
	var row appdata.Deck
	if err := s.tx.GetContext(ctx, &row, query, id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return model.SavedDeck{}, apperror.New(apperror.CodeDeckNotFound, "deck not found")
		}
		return model.SavedDeck{}, err
	}
	var cards []appdata.DeckCard
	if err := s.tx.SelectContext(ctx, &cards, "SELECT deck_id,section_type,oracle_id,quantity,name_snapshot FROM deck_card WHERE deck_id=? ORDER BY section_type,oracle_id", id); err != nil {
		return model.SavedDeck{}, err
	}
	return savedDeck(row, cards), nil
}

// List filters and pages saved definitions before reading their section quantities.
func (s *DeckTx) List(ctx context.Context, params model.DeckListParams, position *DeckPosition, pageSize int) ([]model.SavedDeck, int64, bool, error) {
	base := deckListBase(params.Query)
	statement, args, err := base.Select(goqu.COUNT("*")).ToSQL()
	if err != nil {
		return nil, 0, false, err
	}
	var total int64
	if err := s.tx.GetContext(ctx, &total, statement, args...); err != nil {
		return nil, 0, false, err
	}
	statement, args, err = deckListPage(base, params.Sort, position, pageSize).ToSQL()
	if err != nil {
		return nil, 0, false, err
	}
	var rows []appdata.Deck
	if err := s.tx.SelectContext(ctx, &rows, statement, args...); err != nil {
		return nil, 0, false, err
	}
	more := len(rows) > pageSize
	if more {
		rows = rows[:pageSize]
	}
	if len(rows) == 0 {
		return []model.SavedDeck{}, total, false, nil
	}
	ids := make([]uint64, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	statement, args, err = sqlx.In("SELECT deck_id,section_type,oracle_id,quantity,name_snapshot FROM deck_card WHERE deck_id IN (?) ORDER BY deck_id,section_type,oracle_id", ids)
	if err != nil {
		return nil, 0, false, err
	}
	var cards []appdata.DeckCard
	if err := s.tx.SelectContext(ctx, &cards, statement, args...); err != nil {
		return nil, 0, false, err
	}
	groups := make(map[uint64][]appdata.DeckCard)
	for _, card := range cards {
		groups[card.DeckID] = append(groups[card.DeckID], card)
	}
	result := make([]model.SavedDeck, 0, len(rows))
	for _, row := range rows {
		result = append(result, savedDeck(row, groups[row.ID]))
	}
	return result, total, more, nil
}

func deckListBase(query string) *goqu.SelectDataset {
	dataset := mysqlDialect.From(goqu.T("deck").As("d")).Prepared(true)
	if query != "" {
		dataset = dataset.Where(goqu.L("LOWER(d.name) COLLATE utf8mb4_bin LIKE ? ESCAPE '='", "%"+escapeLike(query)+"%"))
	}
	return dataset
}

func deckListPage(base *goqu.SelectDataset, order string, position *DeckPosition, pageSize int) *goqu.SelectDataset {
	dataset := base.Select(goqu.I("d.id"), goqu.I("d.name"), goqu.L("'' AS source_text"), goqu.I("d.cover_oracle_id"), goqu.I("d.created_at"), goqu.I("d.updated_at"))
	dataset = dataset.SelectAppend(goqu.L(deckStatisticsColumns))
	key := goqu.L("d.updated_at")
	var boundary any
	if position != nil {
		boundary = position.Time
	}
	switch order {
	case "created_desc":
		key = goqu.L("d.created_at")
	case "name_asc":
		key = goqu.L("LOWER(d.name) COLLATE utf8mb4_bin")
		if position != nil {
			boundary = position.Name
		}
	case "card_count_desc":
		key = goqu.L("d.counted_total")
		if position != nil {
			boundary = position.Count
		}
	}
	if position != nil {
		next := key.Lt(boundary)
		if order == "name_asc" {
			next = key.Gt(boundary)
		}
		dataset = dataset.Where(goqu.Or(next, goqu.And(key.Eq(boundary), goqu.I("d.id").Gt(position.ID))))
	}
	if order == "name_asc" {
		return dataset.Order(key.Asc(), goqu.I("d.id").Asc()).Limit(uint(pageSize + 1))
	}
	return dataset.Order(key.Desc(), goqu.I("d.id").Asc()).Limit(uint(pageSize + 1))
}

func savedDeck(row appdata.Deck, cards []appdata.DeckCard) model.SavedDeck {
	result := model.SavedDeck{ID: row.ID, Name: row.Name, SourceText: row.SourceText, CoverOracleID: row.CoverOracleID,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt, Cards: []model.SavedDeckCard{}}
	result.ListStatistics = model.DeckListStatistics{
		CommanderCount: row.CommanderCount, MainboardCount: row.MainboardCount,
		SideboardCount: row.SideboardCount, MaybeboardCount: row.MaybeboardCount, CountedTotal: row.CountedTotal,
		ColorWCount: row.ColorWCount, ColorUCount: row.ColorUCount, ColorBCount: row.ColorBCount,
		ColorRCount: row.ColorRCount, ColorGCount: row.ColorGCount, ColorCCount: row.ColorCCount,
	}
	for _, card := range cards {
		result.Cards = append(result.Cards, model.SavedDeckCard{Section: string(card.SectionType), OracleID: card.OracleID, Quantity: uint64(card.Quantity), Name: card.NameSnapshot})
	}
	return result
}

// Create writes a definition and its entries without committing the transaction.
func (s *DeckTx) Create(ctx context.Context, deck model.SavedDeck) (uint64, error) {
	now := time.Now().UTC()
	args := append([]any{deck.Name, deck.SourceText, deck.CoverOracleID, now, now}, deckStatisticsArgs(deck.ListStatistics)...)
	query := "INSERT INTO deck (name,source_text,cover_oracle_id,created_at,updated_at," + deckStatisticsColumns + ") VALUES (" + strings.TrimSuffix(strings.Repeat("?,", len(args)), ",") + ")"
	result, err := s.tx.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return 0, err
	}
	if err := s.insertCards(ctx, uint64(id), deck.Cards); err != nil {
		return 0, err
	}
	return uint64(id), nil
}

// Replace writes a complete definition after the service has locked and compared it.
func (s *DeckTx) Replace(ctx context.Context, deck model.SavedDeck) error {
	if _, err := s.tx.ExecContext(ctx, "DELETE FROM deck_card WHERE deck_id=?", deck.ID); err != nil {
		return err
	}
	if err := s.insertCards(ctx, deck.ID, deck.Cards); err != nil {
		return err
	}
	args := append([]any{deck.Name, deck.SourceText, deck.CoverOracleID, time.Now().UTC()}, deckStatisticsArgs(deck.ListStatistics)...)
	args = append(args, deck.ID)
	_, err := s.tx.ExecContext(ctx, "UPDATE deck SET name=?,source_text=?,cover_oracle_id=?,updated_at=?,"+strings.ReplaceAll(deckStatisticsColumns, ",", "=?,")+"=? WHERE id=?", args...)
	return err
}

func deckStatisticsArgs(stats model.DeckListStatistics) []any {
	return []any{stats.CommanderCount, stats.MainboardCount, stats.SideboardCount, stats.MaybeboardCount, stats.CountedTotal,
		stats.ColorWCount, stats.ColorUCount, stats.ColorBCount, stats.ColorRCount, stats.ColorGCount, stats.ColorCCount}
}

func (s *DeckTx) insertCards(ctx context.Context, id uint64, cards []model.SavedDeckCard) error {
	for start := 0; start < len(cards); start += 500 {
		batch := cards[start:min(start+500, len(cards))]
		args := make([]any, 0, len(batch)*5)
		for _, card := range batch {
			args = append(args, id, card.Section, card.OracleID, card.Quantity, card.Name)
		}
		query := "INSERT INTO deck_card (deck_id,section_type,oracle_id,quantity,name_snapshot) VALUES " + strings.TrimSuffix(strings.Repeat("(?,?,?,?,?),", len(batch)), ",")
		if _, err := s.tx.ExecContext(ctx, query, args...); err != nil {
			return err
		}
	}
	return nil
}

// Delete removes a locked definition and its foreign-key cascaded entries.
func (s *DeckTx) Delete(ctx context.Context, id uint64) error {
	_, err := s.tx.ExecContext(ctx, "DELETE FROM deck WHERE id=?", id)
	return err
}

// Personal reads logical ownership, counted usage, and newest-first personal printing candidates.
func (s *DeckTx) Personal(ctx context.Context, oracles []string) (model.DeckPersonal, error) {
	return s.personal(ctx, oracles, oracles)
}

// ListPersonal reads logical ownership and usage, with printing candidates limited to cover cards.
func (s *DeckTx) ListPersonal(ctx context.Context, oracles, covers []string) (model.DeckPersonal, error) {
	return s.personal(ctx, oracles, covers)
}

func (s *DeckTx) personal(ctx context.Context, oracles, printingOracles []string) (model.DeckPersonal, error) {
	result := model.DeckPersonal{Owned: map[string]uint64{}, AllQuantity: map[string]uint64{}, UsingDecks: map[string]uint64{}, PrintingCandidates: []model.DeckPersonalPrinting{}}
	for start := 0; start < len(oracles); start += 500 {
		ids := oracles[start:min(start+500, len(oracles))]
		query, args, err := sqlx.In(`SELECT r.oracle_id,SUM(c.normal_quantity+c.foil_quantity) AS quantity
 FROM card_print_ref r JOIN collection_item c ON c.printing_uuid=r.printing_uuid WHERE r.oracle_id IN (?) GROUP BY r.oracle_id`, ids)
		if err != nil {
			return result, err
		}
		var owned []deckPersonalRow
		if err := s.tx.SelectContext(ctx, &owned, query, args...); err != nil {
			return result, err
		}
		for _, row := range owned {
			result.Owned[row.OracleID] = row.Quantity
		}
		query, args, err = sqlx.In(`SELECT oracle_id,deck_id,SUM(quantity) AS quantity FROM deck_card
 WHERE oracle_id IN (?) AND section_type IN ('commander','mainboard','sideboard') GROUP BY oracle_id,deck_id`, ids)
		if err != nil {
			return result, err
		}
		var usage []deckPersonalRow
		if err := s.tx.SelectContext(ctx, &usage, query, args...); err != nil {
			return result, err
		}
		for _, row := range usage {
			result.AllQuantity[row.OracleID] += row.Quantity
			result.UsingDecks[row.OracleID]++
		}
	}
	for start := 0; start < len(printingOracles); start += 500 {
		ids := printingOracles[start:min(start+500, len(printingOracles))]
		query, args, err := sqlx.In(deckPersonalPrintingsQuery, ids, ids)
		if err != nil {
			return result, err
		}
		var candidates []deckPrintingCandidateRow
		if err := s.tx.SelectContext(ctx, &candidates, query, args...); err != nil {
			return result, err
		}
		for _, row := range candidates {
			result.PrintingCandidates = append(result.PrintingCandidates, model.DeckPersonalPrinting{UUID: row.UUID, OracleID: row.OracleID, Owned: row.Owned})
		}
	}
	return result, nil
}

// Usage returns a logical card's saved deck usage, excluding maybeboard quantities.
func (s *DeckTx) Usage(ctx context.Context, oracle *string) ([]model.DeckUsage, error) {
	result := []model.DeckUsage{}
	if oracle == nil {
		return result, nil
	}
	var rows []deckUsageRow
	if err := s.tx.SelectContext(ctx, &rows, `SELECT d.id,d.name,c.quantity,c.section_type FROM deck_card c JOIN deck d ON d.id=c.deck_id
 WHERE c.oracle_id=? AND c.section_type IN ('commander','mainboard','sideboard')
 ORDER BY d.updated_at DESC,d.id ASC,FIELD(c.section_type,'commander','mainboard','sideboard')`, *oracle); err != nil {
		return nil, err
	}
	positions := make(map[uint64]int)
	for _, row := range rows {
		index, ok := positions[row.ID]
		if !ok {
			index = len(result)
			positions[row.ID] = index
			result = append(result, model.DeckUsage{ID: row.ID, Name: row.Name, Sections: []string{}})
		}
		result[index].Quantity += row.Quantity
		result[index].Sections = append(result[index].Sections, row.Section)
	}
	return result, nil
}
