package store

import (
	"context"
	"sort"
	"strings"

	"github.com/jmoiron/sqlx"

	"mtgnissa/internal/cardimage"
	"mtgnissa/internal/model"
)

type deckFaceRow struct {
	faceRow
	ProducedMana    *string `db:"produced_mana"`
	CommanderLeader bool    `db:"commander_leader"`
}

type deckTagRow struct {
	OracleID string `db:"oracle_id"`
	Label    string `db:"label"`
}

type deckNameRow struct {
	MatchedName     string  `db:"matched_name"`
	Name            string  `db:"canonical_name"`
	OracleID        *string `db:"oracle_id"`
	CommanderLeader bool    `db:"commander_leader"`
}

type deckFallbackPrintingRow struct {
	OracleID string  `db:"oracle_id"`
	UUID     *string `db:"printing_uuid"`
}

// The outer query reads only distinct Oracle keys; each lookup stops at one valid entry.
const deckFallbackPrintingsQuery = `SELECT wanted.oracle_id,
 (SELECT p.uuid FROM mtgnissa_card c
  JOIN mtgnissa_card_printing p ON p.card_uuid=c.uuid
  WHERE c.oracle_id=wanted.oracle_id AND c.face_index IN (-1,0)
  LIMIT 1) AS printing_uuid
 FROM (SELECT DISTINCT oracle_id FROM mtgnissa_card WHERE oracle_id IN (?)) wanted`

const deckNamesQuery = `SELECT name AS matched_name,name AS canonical_name,NULLIF(oracle_id,'') AS oracle_id,commander_leader
 FROM mtgnissa_card WHERE face_index IN (-1,0) AND name IN (?)
 UNION
 SELECT face_name AS matched_name,name AS canonical_name,NULLIF(oracle_id,'') AS oracle_id,commander_leader
 FROM mtgnissa_card WHERE face_index IN (-1,0) AND face_name IN (?)`

// DeckFallbackPrintings returns at most one arbitrary main-face language entry per Oracle.
func (s *CardTx) DeckFallbackPrintings(ctx context.Context, oracles []string) ([]model.DeckPrinting, error) {
	result := make([]model.DeckPrinting, 0, len(oracles))
	if len(oracles) == 0 {
		return result, nil
	}
	query, args, err := sqlx.In(deckFallbackPrintingsQuery, oracles)
	if err != nil {
		return nil, err
	}
	var rows []deckFallbackPrintingRow
	if err := s.tx.SelectContext(ctx, &rows, query, args...); err != nil {
		return nil, err
	}
	for _, row := range rows {
		if row.UUID != nil && *row.UUID != "" {
			result = append(result, model.DeckPrinting{UUID: *row.UUID, OracleID: row.OracleID})
		}
	}
	return result, nil
}

// DeckCards reads the requested printings in the active Card DB snapshot.
func (s *CardTx) DeckCards(ctx context.Context, ids []string) (map[string]model.DeckCardData, error) {
	return deckCardsByPrinting(ctx, s.tx, ids, s.imageBuilder)
}

// DeckCoverSummaries reads selected cover summaries in the active Card DB snapshot.
func (s *CardTx) DeckCoverSummaries(ctx context.Context, ids []string) (map[string]model.CardSummary, error) {
	return summariesByPrinting(ctx, s.tx, ids, s.imageBuilder)
}

func deckCardsByPrinting(ctx context.Context, tx *sqlx.Tx, ids []string, imageBuilder cardimage.Builder) (map[string]model.DeckCardData, error) {
	result := make(map[string]model.DeckCardData)
	for start := 0; start < len(ids); start += 500 {
		query, args, err := sqlx.In(strings.Replace(printingQuery, "SELECT ", "SELECT c.produced_mana,main.commander_leader,", 1)+" WHERE p.uuid IN (?)", ids[start:min(start+500, len(ids))])
		if err != nil {
			return nil, err
		}
		var rows []deckFaceRow
		if err := tx.SelectContext(ctx, &rows, query, args...); err != nil {
			return nil, err
		}
		groups := make(map[[2]string][]deckFaceRow)
		for _, row := range rows {
			key := [2]string{row.SourceID, row.LanguageCode}
			groups[key] = append(groups[key], row)
		}
		for _, group := range groups {
			sort.Slice(group, func(i, j int) bool {
				if group[i].Index != group[j].Index {
					return group[i].Index < group[j].Index
				}
				return group[i].UUID < group[j].UUID
			})
			faces := make([]faceRow, 0, len(group))
			for _, row := range group {
				faces = append(faces, row.faceRow)
			}
			card, texts := summarize(faces, imageBuilder)
			produced := []string{}
			if group[0].ProducedMana != nil && *group[0].ProducedMana != "" {
				produced = strings.Split(*group[0].ProducedMana, ",")
			}
			result[card.PrintingUUID] = model.DeckCardData{Card: card, Faces: texts, ProducedMana: produced, OracleTags: []string{}, CommanderLeader: group[0].CommanderLeader}
		}
	}
	return result, nil
}

// DeckTags resolves all functional labels without filtering mapping weights.
func (s *CardTx) DeckTags(ctx context.Context, oracles []string) (map[string][]string, error) {
	result := make(map[string][]string)
	for start := 0; start < len(oracles); start += 500 {
		query, args, err := sqlx.In(`SELECT m.oracle_id,t.label FROM oracle_tag_mapping m JOIN oracle_tag t ON t.tag_id=m.tag_id WHERE m.oracle_id IN (?) ORDER BY m.oracle_id,t.label,t.tag_id`, oracles[start:min(start+500, len(oracles))])
		if err != nil {
			return nil, err
		}
		var rows []deckTagRow
		if err := s.tx.SelectContext(ctx, &rows, query, args...); err != nil {
			return nil, err
		}
		for _, row := range rows {
			labels := result[row.OracleID]
			if len(labels) == 0 || labels[len(labels)-1] != row.Label {
				result[row.OracleID] = append(labels, row.Label)
			}
		}
	}
	return result, nil
}

// DeckNames matches English names and reads canonical names, Oracle identities, and main-face commander eligibility.
func (s *CardStore) DeckNames(ctx context.Context, names []string) ([]model.DeckName, error) {
	result := []model.DeckName{}
	for start := 0; start < len(names); start += 500 {
		batch := names[start:min(start+500, len(names))]
		query, args, err := sqlx.In(deckNamesQuery, batch, batch)
		if err != nil {
			return nil, err
		}
		var rows []deckNameRow
		if err := s.db.SelectContext(ctx, &rows, query, args...); err != nil {
			return nil, err
		}
		for _, row := range rows {
			result = append(result, model.DeckName{MatchedName: row.MatchedName, Name: row.Name, OracleID: row.OracleID, CommanderLeader: row.CommanderLeader})
		}
	}
	return result, nil
}
