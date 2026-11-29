package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/jmoiron/sqlx"

	"mtgnissa/internal/apperror"
	"mtgnissa/internal/cardimage"
	"mtgnissa/internal/model"
)

type setPrintingRow struct {
	UUID     string  `db:"printing_uuid"`
	FaceUUID string  `db:"face_uuid"`
	ImageID  *string `db:"image_id"`
}

type setFaceRow struct {
	faceRow
	FaceUUID string `db:"face_uuid"`
}

// Keep identity and image reads on the covering index instead of the unique
// card/language index, which requires fetching each printing's data page.
const setPrintingsQuery = `SELECT p.uuid AS printing_uuid,p.card_uuid AS face_uuid,p.scryfall_id AS image_id
 FROM mtgnissa_card c JOIN mtgnissa_card_printing p FORCE INDEX (idx_mtgnissa_card_printing_card_lang_image)
 ON p.card_uuid=c.uuid WHERE c.set_code=? AND p.language_code=?`

const setFacesQuery = `SELECT c.uuid AS face_uuid,` + cardFaceSummaryColumns + `
 FROM mtgnissa_card c
 JOIN scryfall_layout ly ON ly.code=c.layout
 LEFT JOIN card_translation ct ON ct.card_id=c.uuid
 WHERE c.set_code=?`

// CardSet reads the ordinary-card list's series metadata and type.
func (s *CardTx) CardSet(ctx context.Context, code string) (model.SetRef, string, error) {
	var set setRow
	err := s.tx.GetContext(ctx, &set, `SELECT s.code, s.name, s.set_type, s.released_at,
 COALESCE((SELECT MIN(NULLIF(TRIM(st.name),'')) FROM set_translation st WHERE st.code=s.code),s.name) AS display_name
 FROM mtgnissa_set s WHERE s.code=?`, code)
	if errors.Is(err, sql.ErrNoRows) {
		return model.SetRef{}, "", apperror.New(apperror.CodeSetNotFound, "set not found")
	}
	if err != nil {
		return model.SetRef{}, "", err
	}
	return model.SetRef{Code: set.Code, Name: set.Name, DisplayName: set.DisplayName, ReleasedAt: set.ReleasedAt}, set.Kind, nil
}

// CardLanguage reads language dictionary metadata, returning nil when none matches.
func (s *CardTx) CardLanguage(ctx context.Context, language string) (*model.Language, error) {
	var lang languageRow
	if err := s.tx.GetContext(ctx, &lang, "SELECT code, sort_order FROM scryfall_language WHERE code=?", language); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return &model.Language{Code: lang.Code, SortOrder: lang.SortOrder}, nil
}

// SetCards reads the complete lightweight printings for a series and language.
func (s *CardTx) SetCards(ctx context.Context, set model.SetRef, language model.Language, query string) ([]model.CardSummary, error) {
	return readSetSummaries(ctx, s.tx,
		setRow{Code: set.Code, Name: set.Name, DisplayName: set.DisplayName, ReleasedAt: set.ReleasedAt},
		languageRow{Code: language.Code, SortOrder: language.SortOrder}, query, s.imageBuilder)
}

func readSetSummaries(ctx context.Context, tx *sqlx.Tx, set setRow, language languageRow, name string, imageBuilder cardimage.Builder) ([]model.CardSummary, error) {
	var sources []string
	if name != "" {
		pattern := strings.NewReplacer("=", "==", "%", "=%", "_", "=_").Replace(name)
		if err := tx.SelectContext(ctx, &sources, `SELECT DISTINCT c.scryfall_id
 FROM mtgnissa_card_printing p JOIN mtgnissa_card c ON c.uuid=p.card_uuid
 WHERE c.set_code=? AND p.language_code=? AND p.printed_name LIKE ? ESCAPE '='`, set.Code, language.Code, "%"+pattern+"%"); err != nil {
			return nil, err
		}
		if len(sources) == 0 {
			return []model.CardSummary{}, nil
		}
	}
	query, args, err := setListQuery(setPrintingsQuery, []any{set.Code, language.Code}, sources)
	if err != nil {
		return nil, err
	}
	var printings []setPrintingRow
	if err := tx.SelectContext(ctx, &printings, query, args...); err != nil {
		return nil, err
	}
	if len(printings) == 0 {
		return []model.CardSummary{}, nil
	}
	query, args, err = setListQuery(setFacesQuery, []any{set.Code}, sources)
	if err != nil {
		return nil, err
	}
	var faces []setFaceRow
	if err := tx.SelectContext(ctx, &faces, query, args...); err != nil {
		return nil, err
	}
	return setSummaries(faces, printings, set, language, imageBuilder), nil
}

func setListQuery(query string, args []any, sources []string) (string, []any, error) {
	if len(sources) > 0 {
		query += " AND c.scryfall_id IN (?)"
		args = append(args, sources)
	}
	return sqlx.In(query, args...)
}

func setSummaries(faces []setFaceRow, printings []setPrintingRow, set setRow, language languageRow, imageBuilder cardimage.Builder) []model.CardSummary {
	byFace := make(map[string]setPrintingRow, len(printings))
	for _, printing := range printings {
		byFace[printing.FaceUUID] = printing
	}
	mainPrintings := make(map[string]string)
	for _, face := range faces {
		if face.Index == -1 || face.Index == 0 {
			if printing, ok := byFace[face.FaceUUID]; ok {
				mainPrintings[face.SourceID] = printing.UUID
			}
		}
	}
	rows := make([]faceRow, 0, len(faces))
	for _, face := range faces {
		id, ok := mainPrintings[face.SourceID]
		if !ok {
			continue
		}
		row := face.faceRow
		row.UUID = id
		row.ImageID = row.SourceID
		if printing, ok := byFace[face.FaceUUID]; ok && printing.ImageID != nil && *printing.ImageID != "" {
			row.ImageID = *printing.ImageID
		}
		row.SetCode, row.SetName, row.SetDisplayName, row.SetReleasedAt = set.Code, set.Name, set.DisplayName, set.ReleasedAt
		row.LanguageCode, row.LanguageOrder = language.Code, language.SortOrder
		rows = append(rows, row)
	}
	items := make([]model.CardSummary, 0)
	for _, group := range groupFaces(rows) {
		card, _ := summarize(group, imageBuilder)
		items = append(items, card)
	}
	sortSummaries(items)
	return items
}
