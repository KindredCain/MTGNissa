package store

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"github.com/jmoiron/sqlx"

	"mtgnissa/internal/apperror"
	"mtgnissa/internal/model"
)

type oracleContextRow struct {
	Kind        string     `db:"kind"`
	PublishedAt *time.Time `db:"published_at"`
	ID          string     `db:"entry_id"`
	Text        string     `db:"text"`
}

const versionQuery = `SELECT p.uuid AS printing_uuid, NULLIF(c.oracle_id,'') AS oracle_id,
 s.code AS set_code, s.name AS set_name,
 COALESCE((SELECT MIN(NULLIF(TRIM(st.name),'')) FROM set_translation st WHERE st.code=s.code),s.name) AS set_display_name,
 s.released_at AS set_released_at, c.collector_number, c.released_at,
 l.code AS language_code, l.sort_order AS language_order
 FROM mtgnissa_card_printing p JOIN mtgnissa_card c ON c.uuid=p.card_uuid
 JOIN mtgnissa_set s ON s.code=c.set_code JOIN scryfall_language l ON l.code=p.language_code
`

const previewQuery = `SELECT c.face_index,
 COALESCE(NULLIF(c.face_name,''),c.name) AS face_name,
 COALESCE(NULLIF(ct.face_name,''),NULLIF(ct.name,''),
  (SELECT MIN(NULLIF(t.translated_name,'')) FROM card_oracle_translation_mapping m
   JOIN oracle_translation t ON t.face_oracle_id=m.face_oracle_id WHERE m.card_uuid=c.uuid),
  NULLIF(c.face_name,''),c.name) AS display_name,
 c.type_line,COALESCE(NULLIF(ct.type_line,''),
  (SELECT MIN(NULLIF(t.translated_type,'')) FROM card_oracle_translation_mapping m
   JOIN oracle_translation t ON t.face_oracle_id=m.face_oracle_id WHERE m.card_uuid=c.uuid),c.type_line) AS display_type_line,
 c.oracle_text,COALESCE(NULLIF(ct.text,''),
  (SELECT MIN(NULLIF(t.translated_text,'')) FROM card_oracle_translation_mapping m
   JOIN oracle_translation t ON t.face_oracle_id=m.face_oracle_id WHERE m.card_uuid=c.uuid),c.oracle_text) AS display_oracle_text
 FROM mtgnissa_card_printing p
 JOIN mtgnissa_card main ON main.uuid=p.card_uuid AND main.face_index IN (-1,0)
 JOIN mtgnissa_card c ON c.scryfall_id=main.scryfall_id
 LEFT JOIN card_translation ct ON ct.card_id=c.uuid
 WHERE p.uuid=? ORDER BY c.face_index,c.uuid`

func readPrinting(ctx context.Context, tx *sqlx.Tx, id string) ([]faceRow, error) {
	var rows []faceRow
	if err := tx.SelectContext(ctx, &rows, printingQuery+" WHERE p.uuid=?", id); err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, apperror.New(apperror.CodeCardNotFound, "card printing not found or not a main-face entry")
	}
	return rows, nil
}

// Preview reads one printing's face text without versions, rulings, or personal data.
func (s *CardStore) Preview(ctx context.Context, id string) ([]model.CardPreviewFace, error) {
	var rows []faceRow
	if err := s.db.SelectContext(ctx, &rows, previewQuery, id); err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, apperror.New(apperror.CodeCardNotFound, "card printing not found or not a main-face entry")
	}
	return previewFaces(rows), nil
}

// ImagePreview reads only image sources and tooltip text for a main-face printing.
func (s *CardStore) ImagePreview(ctx context.Context, id string, baseImage bool) (model.CardImagePreview, error) {
	query := strings.Replace(previewQuery, "SELECT c.face_index,", `SELECT main.scryfall_id AS source_id,main.layout,ly.face_category,
 COALESCE(NULLIF(p.scryfall_id,''),main.scryfall_id) AS image_id,c.face_index,`, 1)
	query = strings.Replace(query, " LEFT JOIN card_translation", " JOIN scryfall_layout ly ON ly.code=main.layout\n LEFT JOIN card_translation", 1)
	var rows []faceRow
	if err := s.db.SelectContext(ctx, &rows, query, id); err != nil {
		return model.CardImagePreview{}, err
	}
	if len(rows) == 0 {
		return model.CardImagePreview{}, apperror.New(apperror.CodeCardNotFound, "card printing not found or not a main-face entry")
	}
	main := rows[0]
	if baseImage {
		main.ImageID = main.SourceID
	}
	images := model.CardImages{FrontURLs: s.imageBuilder.URLs(main.SourceID, main.ImageID, "front")}
	if distinctBack(main) {
		images.BackURLs = s.imageBuilder.URLs(main.SourceID, main.ImageID, "back")
	}
	return model.CardImagePreview{Images: images, Faces: previewFaces(rows)}, nil
}

func previewFaces(rows []faceRow) []model.CardPreviewFace {
	faces := make([]model.CardPreviewFace, 0, len(rows))
	for _, row := range rows {
		faces = append(faces, model.CardPreviewFace{
			FaceIndex: row.Index, Name: row.FaceName, DisplayName: row.DisplayName,
			TypeLine: row.TypeLine, DisplayTypeLine: row.DisplayTypeLine,
			OracleText: row.Text, DisplayOracleText: row.DisplayText,
		})
	}
	return faces
}

// Detail reads printing attributes, versions, and Oracle entries in one Card DB snapshot.
func (s *CardStore) Detail(ctx context.Context, id string) (model.CardDetailData, error) {
	tx, err := s.db.BeginTxx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return model.CardDetailData{}, err
	}
	defer tx.Rollback()
	rows, err := readPrinting(ctx, tx, id)
	if err != nil {
		return model.CardDetailData{}, err
	}
	card, faces := summarize(rows, s.imageBuilder)
	data := model.CardDetailData{Card: card, Faces: faces, Rulings: []model.Ruling{}, Tags: []model.OracleTagLabel{}}
	condition := " WHERE c.set_code=? AND c.collector_number=? AND c.face_index IN (-1,0)"
	args := []any{card.Set.Code, card.CollectorNumber}
	if card.OracleID != nil {
		condition = " WHERE c.oracle_id=? AND c.face_index IN (-1,0)"
		args = []any{*card.OracleID}
	}
	var versions []faceRow
	if err := tx.SelectContext(ctx, &versions, versionQuery+condition, args...); err != nil {
		return model.CardDetailData{}, err
	}
	for _, row := range versions {
		data.Versions = append(data.Versions, model.CardVersionCandidate{
			Set:             model.SetRef{Code: row.SetCode, Name: row.SetName, DisplayName: row.SetDisplayName, ReleasedAt: row.SetReleasedAt},
			CollectorNumber: row.Number, ReleasedAt: row.ReleasedAt, PrintingUUID: row.UUID, OracleID: row.OracleID,
			Language: model.Language{Code: row.LanguageCode, SortOrder: row.LanguageOrder},
		})
	}
	if card.OracleID != nil {
		var entries []oracleContextRow
		if err := tx.SelectContext(ctx, &entries, `
 SELECT 'ruling' AS kind,r.published_at,r.ruling_key AS entry_id,COALESCE(NULLIF(t.translation,''),r.text) AS text
 FROM oracle_ruling r LEFT JOIN ruling_translation t ON t.ruling_key=r.ruling_key
 WHERE r.oracle_id=?
 UNION ALL
 SELECT 'tag' AS kind,NULL AS published_at,t.tag_id AS entry_id,t.label AS text
 FROM oracle_tag_mapping m JOIN oracle_tag t ON t.tag_id=m.tag_id WHERE m.oracle_id=?
 ORDER BY kind ASC,published_at DESC,entry_id ASC`, *card.OracleID, *card.OracleID); err != nil {
			return model.CardDetailData{}, err
		}
		for _, entry := range entries {
			if entry.Kind == "ruling" {
				data.Rulings = append(data.Rulings, model.Ruling{PublishedAt: *entry.PublishedAt, Text: entry.Text})
			} else {
				data.Tags = append(data.Tags, model.OracleTagLabel{ID: entry.ID, Label: entry.Text})
			}
		}
	}
	return data, tx.Commit()
}
