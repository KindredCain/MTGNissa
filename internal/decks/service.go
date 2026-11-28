package decks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"mtgnissa/internal/apperror"
	"mtgnissa/internal/idempotency"
	"mtgnissa/internal/model"
	"mtgnissa/internal/store"
)

// Service coordinates saved deck operations, display selection, and editor queries.
type Service struct {
	cards    *store.CardStore
	app      *store.AppTransactions
	intents  *idempotency.Cache
	pageSize int
}

type missingDeckOracleError struct {
	OracleID string
}

var sectionOrder = []string{"commander", "mainboard", "sideboard", "maybeboard"}

func (e *missingDeckOracleError) Error() string {
	return fmt.Sprintf("deck Oracle %s has no available printing", e.OracleID)
}

// NewService creates the deck API with shared Card DB access and App DB transactions.
func NewService(cards *store.CardStore, app *store.AppTransactions, intents *idempotency.Cache, pageSize int) *Service {
	return &Service{cards: cards, app: app, intents: intents, pageSize: pageSize}
}

// Detail reads a saved deck and derives its authoritative display and personal statistics.
func (s *Service) Detail(ctx context.Context, id uint64) (model.DeckDetail, error) {
	var deck model.SavedDeck
	var personal model.DeckPersonal
	err := s.app.WithAppRead(ctx, func(tx *store.AppTx) error {
		var err error
		deck, err = tx.Decks.Get(ctx, id, false)
		if err != nil {
			return err
		}
		personal, err = tx.Decks.Personal(ctx, deckOracles([]model.SavedDeck{deck}))
		return err
	})
	if err != nil {
		return model.DeckDetail{}, safeError(err)
	}
	data, err := s.display(ctx, deckOracles([]model.SavedDeck{deck}), personal.PrintingStates, true)
	if err != nil {
		return model.DeckDetail{}, safeError(err)
	}
	return buildDetail(deck, data, personal), nil
}

// List returns a cursor page using saved deck state only.
func (s *Service) List(ctx context.Context, params model.DeckListParams) (model.DeckPage, error) {
	params.Query = strings.ToLower(strings.TrimSpace(params.Query))
	if params.Sort == "" {
		params.Sort = "updated_desc"
	}
	fingerprint := cursorFingerprint("decks", 0, params.Query, params.Sort)
	var position *store.DeckPosition
	if params.Cursor != "" {
		decoded, err := decodeCursor(params.Cursor, fingerprint, "decks")
		if err != nil {
			return model.DeckPage{}, err
		}
		position = &store.DeckPosition{ID: decoded.ID, Name: decoded.Name, Time: decoded.Time, Count: decoded.Count}
	}
	page := model.DeckPage{Items: []model.DeckListItem{}}
	var selected []model.SavedDeck
	var personal model.DeckPersonal
	err := s.app.WithAppRead(ctx, func(tx *store.AppTx) error {
		var more bool
		var err error
		selected, page.Total, more, err = tx.Decks.List(ctx, params, position, s.pageSize)
		if err != nil {
			return err
		}
		if more {
			cursor, err := encodeCursor("decks", fingerprint, deckPosition(selected[len(selected)-1], params.Sort))
			if err != nil {
				return err
			}
			page.NextCursor = &cursor
		}
		personal, err = tx.Decks.ListPersonal(ctx, deckOracles(selected), deckCoverOracles(selected))
		return err
	})
	if err != nil {
		return model.DeckPage{}, safeError(err)
	}
	covers, err := s.listCovers(ctx, deckCoverOracles(selected), personal.PrintingStates)
	if err != nil {
		return model.DeckPage{}, safeError(err)
	}
	for _, deck := range selected {
		page.Items = append(page.Items, buildListItem(deck, covers, personal))
	}
	return page, nil
}

// Create commits one empty definition and creation log, then rereads its current identity.
func (s *Service) Create(ctx context.Context, name, key string) (model.DeckIdentity, bool, error) {
	name, err := normalizeName(name)
	if err != nil {
		return model.DeckIdentity{}, false, err
	}
	body, _ := json.Marshal(struct {
		Name string `json:"name"`
	}{name})
	id, duplicate, err := s.intents.DoResource(ctx, key, "POST /api/v1/decks|"+string(body), func() (uint64, error) {
		var id uint64
		err := s.app.WithAppTx(ctx, func(tx *store.AppTx) error {
			var err error
			id, err = tx.Decks.Create(ctx, model.SavedDeck{Name: name, SourceText: "About\nName " + name + "\n\nDeck"})
			if err != nil {
				return err
			}
			return tx.OperationLogs.AppendDeck(ctx, "create", id, name)
		})
		return id, err
	})
	if err != nil {
		return model.DeckIdentity{}, false, safeError(err)
	}
	identity, err := s.identity(ctx, id)
	return identity, duplicate, safeError(err)
}

// Copy commits a renamed snapshot of the source and retains the new ID for retries.
func (s *Service) Copy(ctx context.Context, id uint64, key string) (model.DeckIdentity, bool, error) {
	newID, duplicate, err := s.intents.DoResource(ctx, key, fmt.Sprintf("POST /api/v1/decks/%d/copies", id), func() (uint64, error) {
		var created uint64
		err := s.app.WithAppTx(ctx, func(tx *store.AppTx) error {
			source, err := tx.Decks.Get(ctx, id, true)
			if err != nil {
				return err
			}
			name, err := normalizeName(copyName(source.Name))
			if err != nil {
				return err
			}
			source.SourceText = strings.Replace(source.SourceText, "Name "+source.Name, "Name "+name, 1)
			source.Name = name
			if err := validateCode(source.SourceText); err != nil {
				return err
			}
			created, err = tx.Decks.Create(ctx, source)
			if err != nil {
				return err
			}
			return tx.OperationLogs.AppendDeck(ctx, "copy", created, name)
		})
		return created, err
	})
	if err != nil {
		return model.DeckIdentity{}, false, safeError(err)
	}
	identity, err := s.identity(ctx, newID)
	return identity, duplicate, safeError(err)
}

// Delete serializes with saves, deletes the definition, and logs its previous name.
func (s *Service) Delete(ctx context.Context, id uint64) error {
	err := s.app.WithAppTx(ctx, func(tx *store.AppTx) error {
		deck, err := tx.Decks.LockIdentity(ctx, id)
		if err != nil {
			return err
		}
		if err := tx.Decks.Delete(ctx, id); err != nil {
			return err
		}
		return tx.OperationLogs.AppendDeck(ctx, "delete", id, deck.Name)
	})
	return safeError(err)
}

// Save validates logical card identities before atomically replacing a locked definition.
func (s *Service) Save(ctx context.Context, id uint64, input model.DeckSave) (model.DeckDetail, error) {
	name, err := normalizeName(input.Name)
	if err != nil {
		return model.DeckDetail{}, err
	}
	ids := []string{}
	seen := map[string]bool{}
	for _, section := range input.Sections {
		for _, card := range section.Cards {
			oracle := strings.ToLower(card.OracleID)
			if !seen[oracle] {
				ids = append(ids, oracle)
				seen[oracle] = true
			}
		}
	}
	if input.CoverOracleID != nil {
		oracle := strings.ToLower(*input.CoverOracleID)
		if !seen[oracle] {
			ids = append(ids, oracle)
		}
	}
	personal, err := s.personal(ctx, id, ids)
	if err != nil {
		return model.DeckDetail{}, safeError(err)
	}
	data, err := s.display(ctx, ids, personal.PrintingStates, false)
	if err != nil {
		return model.DeckDetail{}, saveReferenceError(err, input)
	}
	next, err := normalizeSave(id, name, input, data)
	if err != nil {
		return model.DeckDetail{}, err
	}
	next.SourceText = standardCode(next, data)
	if err := validateCode(next.SourceText); err != nil {
		return model.DeckDetail{}, err
	}
	err = s.app.WithAppTx(ctx, func(tx *store.AppTx) error {
		current, err := tx.Decks.Get(ctx, id, true)
		if err != nil {
			return err
		}
		if sameDefinition(current, next) {
			return nil
		}
		next.ListStatistics = calculateListStatistics(next, data)
		if err := tx.Decks.Replace(ctx, next); err != nil {
			return err
		}
		return tx.OperationLogs.AppendDeck(ctx, "save", id, next.Name)
	})
	if err != nil {
		return model.DeckDetail{}, safeError(err)
	}
	return s.Detail(ctx, id)
}

// CardContexts returns request-ordered display contexts with current-deck usage excluded.
func (s *Service) CardContexts(ctx context.Context, id uint64, ids []string) ([]model.DeckEditCardContext, error) {
	if _, err := s.identity(ctx, id); err != nil {
		return nil, safeError(err)
	}
	oracles := make([]string, len(ids))
	for i, oracle := range ids {
		oracles[i] = strings.ToLower(oracle)
	}
	personal, current, err := s.personalWithCurrent(ctx, id, oracles)
	if err != nil {
		return nil, safeError(err)
	}
	data, err := s.display(ctx, oracles, personal.PrintingStates, true)
	if err != nil {
		return nil, contextReferenceError(err, oracles)
	}
	result := make([]model.DeckEditCardContext, 0, len(ids))
	for _, oracle := range oracles {
		item := editContext(data[oracle], personal, current, oracle)
		result = append(result, item)
	}
	return result, nil
}

func contextReferenceError(err error, oracles []string) error {
	var missing *missingDeckOracleError
	if errors.As(err, &missing) {
		for i, oracle := range oracles {
			if oracle == missing.OracleID {
				return invalidCardReference(fmt.Sprintf("oracle_ids[%d]", i))
			}
		}
	}
	return safeError(err)
}

// CandidatePreview reads one candidate printing's images and text for an existing deck.
func (s *Service) CandidatePreview(ctx context.Context, id uint64, printing string, baseImage bool) (model.CardImagePreview, error) {
	if _, err := s.identity(ctx, id); err != nil {
		return model.CardImagePreview{}, safeError(err)
	}
	preview, err := s.cards.ImagePreview(ctx, printing, baseImage)
	return preview, safeError(err)
}

// SearchCards returns matched candidate identities and names before personal version selection.
func (s *Service) SearchCards(ctx context.Context, id uint64, params model.DeckSearchParams) (model.DeckCandidatePage, error) {
	if _, err := s.identity(ctx, id); err != nil {
		return model.DeckCandidatePage{}, safeError(err)
	}
	params.Query = strings.TrimSpace(params.Query)
	mode := "contains"
	if params.Exact {
		mode = "exact"
	}
	fingerprint := cursorFingerprint("deck_cards", id, strings.ToLower(params.Query), mode)
	var position *store.SearchPosition
	if params.Cursor != "" {
		decoded, err := decodeCursor(params.Cursor, fingerprint, "deck_cards")
		if err != nil {
			return model.DeckCandidatePage{}, err
		}
		position = &store.SearchPosition{Name: decoded.Name, OracleID: decoded.OracleID}
	}
	items, total, more, err := s.cards.DeckSearch(ctx, params.Query, params.Exact, position, s.pageSize)
	if err != nil {
		return model.DeckCandidatePage{}, safeError(err)
	}
	page := model.DeckCandidatePage{Items: items, Total: total}
	if more {
		last := items[len(items)-1]
		cursor, err := encodeCursor("deck_cards", fingerprint, cursorPosition{Name: strings.ToLower(last.Name), OracleID: last.OracleID})
		if err != nil {
			return model.DeckCandidatePage{}, safeError(err)
		}
		page.NextCursor = &cursor
	}
	return page, nil
}

// NameSuggestions applies the English/Han threshold before issuing any name lookup.
func (s *Service) NameSuggestions(ctx context.Context, id uint64, query string) ([]string, error) {
	if _, err := s.identity(ctx, id); err != nil {
		return nil, safeError(err)
	}
	query = strings.TrimSpace(query)
	if !suggestionEligible(query) {
		return []string{}, nil
	}
	names, err := s.cards.DeckNameSuggestions(ctx, query)
	return names, safeError(err)
}

func (s *Service) identity(ctx context.Context, id uint64) (model.DeckIdentity, error) {
	var result model.DeckIdentity
	err := s.app.WithAppRead(ctx, func(tx *store.AppTx) error {
		var err error
		result, err = tx.Decks.Identity(ctx, id)
		return err
	})
	return result, err
}

func (s *Service) personal(ctx context.Context, id uint64, oracles []string) (model.DeckPersonal, error) {
	var result model.DeckPersonal
	err := s.app.WithAppRead(ctx, func(tx *store.AppTx) error {
		var err error
		result, err = readPersonal(ctx, tx, id, oracles)
		return err
	})
	return result, err
}

func (s *Service) personalWithCurrent(ctx context.Context, id uint64, oracles []string) (model.DeckPersonal, map[string]uint64, error) {
	var result model.DeckPersonal
	current := map[string]uint64{}
	err := s.app.WithAppRead(ctx, func(tx *store.AppTx) error {
		var err error
		result, err = readPersonal(ctx, tx, id, oracles)
		if err != nil {
			return err
		}
		current, err = tx.Decks.CountedCards(ctx, id)
		return err
	})
	return result, current, err
}

func readPersonal(ctx context.Context, tx *store.AppTx, id uint64, oracles []string) (model.DeckPersonal, error) {
	if _, err := tx.Decks.Identity(ctx, id); err != nil {
		return model.DeckPersonal{}, err
	}
	return tx.Decks.Personal(ctx, oracles)
}

func (s *Service) display(ctx context.Context, oracles []string, states map[string]model.DeckPrintingState, tags bool) (map[string]model.DeckCardData, error) {
	data := make(map[string]model.DeckCardData)
	var labels map[string][]string
	if len(oracles) == 0 {
		return data, nil
	}
	err := s.cards.WithCardRead(ctx, func(tx *store.CardTx) error {
		ids, err := selectDisplayPrintings(ctx, tx, oracles, states)
		if err != nil {
			return err
		}
		data, err = tx.DeckCards(ctx, ids)
		if err != nil {
			return err
		}
		if tags {
			labels, err = tx.DeckTags(ctx, oracles)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	selected := make(map[string]model.DeckCardData, len(oracles))
	for _, card := range data {
		if card.Card.OracleID == nil {
			return nil, fmt.Errorf("selected deck printing has no Oracle identity")
		}
		selected[*card.Card.OracleID] = card
	}
	for _, oracle := range oracles {
		if _, ok := selected[oracle]; !ok {
			return nil, fmt.Errorf("deck Oracle %s identity is unavailable", oracle)
		}
	}
	data = selected
	if !tags {
		return data, nil
	}
	for oracle, card := range data {
		card.OracleTags = append([]string{}, labels[oracle]...)
		data[oracle] = card
	}
	return data, nil
}

func selectDisplayPrintings(ctx context.Context, tx *store.CardTx, oracles []string, states map[string]model.DeckPrintingState) ([]string, error) {
	ids := make([]string, 0, len(oracles))
	for start := 0; start < len(oracles); start += 500 {
		batch := oracles[start:min(start+500, len(oracles))]
		candidates, err := tx.DeckPrintings(ctx, batch)
		if err != nil {
			return nil, err
		}
		selected, err := selectDeckPrintings(batch, candidates, states)
		if err != nil {
			return nil, err
		}
		ids = append(ids, selected...)
	}
	return ids, nil
}

func deckCoverOracles(decks []model.SavedDeck) []string {
	oracles := []string{}
	for _, deck := range decks {
		if deck.CoverOracleID != nil {
			oracles = append(oracles, *deck.CoverOracleID)
		}
	}
	return uniqueStrings(oracles)
}

func (s *Service) listCovers(ctx context.Context, oracles []string, states map[string]model.DeckPrintingState) (map[string]model.CardSummary, error) {
	result := make(map[string]model.CardSummary, len(oracles))
	if len(oracles) == 0 {
		return result, nil
	}
	err := s.cards.WithCardRead(ctx, func(tx *store.CardTx) error {
		ids, err := selectDisplayPrintings(ctx, tx, oracles, states)
		if err != nil {
			return err
		}
		data, err := tx.DeckCoverSummaries(ctx, ids)
		if err != nil {
			return err
		}
		for i, oracle := range oracles {
			result[oracle] = data[ids[i]]
		}
		return nil
	})
	return result, err
}

func normalizeSave(id uint64, name string, input model.DeckSave, data map[string]model.DeckCardData) (model.SavedDeck, error) {
	result := model.SavedDeck{ID: id, Name: name, Cards: []model.SavedDeckCard{}}
	merged := map[[2]string]model.SavedDeckCard{}
	sections := map[string]bool{}
	for i, section := range input.Sections {
		valid := false
		for _, kind := range sectionOrder {
			valid = valid || section.Type == kind
		}
		if !valid || sections[section.Type] {
			return result, fieldError(fmt.Sprintf("sections[%d].type", i), "must_be_a_unique_deck_section")
		}
		sections[section.Type] = true
		for j, card := range section.Cards {
			oracle := strings.ToLower(card.OracleID)
			field := fmt.Sprintf("sections[%d].cards[%d].oracle_id", i, j)
			ref, exists := data[oracle]
			if !exists {
				return result, invalidCardReference(field)
			}
			if section.Type == "commander" && !ref.CommanderLeader {
				return result, fieldError(field, "commander_card_not_eligible")
			}
			key := [2]string{section.Type, oracle}
			old := merged[key]
			if card.Quantity == 0 || card.Quantity > math.MaxUint32 || old.Quantity > math.MaxUint32-card.Quantity {
				return result, fieldError(fmt.Sprintf("sections[%d].cards[%d].quantity", i, j), "quantity_out_of_range")
			}
			merged[key] = model.SavedDeckCard{Section: section.Type, OracleID: oracle, Quantity: old.Quantity + card.Quantity, Name: ref.Card.Name}
		}
	}
	if input.CoverOracleID != nil {
		oracle := strings.ToLower(*input.CoverOracleID)
		if _, exists := data[oracle]; !exists {
			return result, invalidCardReference("cover_oracle_id")
		}
		found := false
		for key := range merged {
			found = found || key[1] == oracle
		}
		if !found {
			return result, fieldError("cover_oracle_id", "cover_card_not_in_deck")
		}
		result.CoverOracleID = &oracle
	}
	for _, card := range merged {
		result.Cards = append(result.Cards, card)
	}
	sort.Slice(result.Cards, func(i, j int) bool {
		a, b := result.Cards[i], result.Cards[j]
		if a.Section != b.Section {
			return a.Section < b.Section
		}
		return a.OracleID < b.OracleID
	})
	return result, nil
}

func sameDefinition(a, b model.SavedDeck) bool {
	if a.Name != b.Name || (a.CoverOracleID == nil) != (b.CoverOracleID == nil) || a.CoverOracleID != nil && *a.CoverOracleID != *b.CoverOracleID || len(a.Cards) != len(b.Cards) {
		return false
	}
	quantities := map[[2]string]uint64{}
	for _, card := range a.Cards {
		quantities[[2]string{card.Section, card.OracleID}] = card.Quantity
	}
	for _, card := range b.Cards {
		if quantities[[2]string{card.Section, card.OracleID}] != card.Quantity {
			return false
		}
	}
	return true
}

func invalidCardReference(field string) error {
	return apperror.WithDetails(apperror.CodeCardReferenceInvalid, "deck card reference is unavailable", []apperror.Detail{{Field: field, Reason: "card_reference_invalid"}})
}

func saveReferenceError(err error, input model.DeckSave) error {
	var missing *missingDeckOracleError
	if errors.As(err, &missing) {
		for i, section := range input.Sections {
			for j, card := range section.Cards {
				if strings.ToLower(card.OracleID) == missing.OracleID {
					return invalidCardReference(fmt.Sprintf("sections[%d].cards[%d].oracle_id", i, j))
				}
			}
		}
		if input.CoverOracleID != nil && strings.ToLower(*input.CoverOracleID) == missing.OracleID {
			return invalidCardReference("cover_oracle_id")
		}
	}
	return safeError(err)
}

func normalizeName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if strings.ContainsAny(name, "\r\n\v\f\u0085\u2028\u2029") {
		return "", fieldError("name", "must_not_contain_line_breaks")
	}
	if name == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > 255 || strings.ContainsRune(name, 0) {
		return "", fieldError("name", "must_be_1_to_255_characters_without_nul")
	}
	return name, nil
}

func copyName(name string) string {
	prefix := "复制 "
	runes := []rune(name)
	return prefix + string(runes[:min(len(runes), 255-utf8.RuneCountInString(prefix))])
}

func suggestionEligible(query string) bool {
	english, han := 0, 0
	for _, r := range query {
		if r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' {
			english++
		}
		if unicode.Is(unicode.Han, r) {
			han++
		}
	}
	return english >= 3 || han >= 2
}

func deckOracles(decks []model.SavedDeck) []string {
	ids := []string{}
	for _, deck := range decks {
		for _, card := range deck.Cards {
			ids = append(ids, card.OracleID)
		}
		if deck.CoverOracleID != nil {
			ids = append(ids, *deck.CoverOracleID)
		}
	}
	return uniqueStrings(ids)
}

func uniqueStrings(values []string) []string {
	set := make(map[string]bool)
	for _, value := range values {
		set[value] = true
	}
	result := make([]string, 0, len(set))
	for value := range set {
		result = append(result, value)
	}
	sort.Strings(result)
	return result
}

func fieldError(field, reason string) error {
	return apperror.WithDetails(apperror.CodeValidationFailed, "deck input is invalid", []apperror.Detail{{Field: field, Reason: reason}})
}

func safeError(err error) error {
	if err == nil {
		return nil
	}
	var appErr *apperror.Error
	if errors.As(err, &appErr) {
		return err
	}
	return apperror.Wrap(apperror.CodeDependencyUnavailable, "deck or card data is temporarily unavailable", err)
}

func selectDeckPrintings(oracles []string, candidates []model.DeckPrinting, states map[string]model.DeckPrintingState) ([]string, error) {
	selected := make(map[string]model.DeckPrinting)
	for _, row := range candidates {
		old, exists := selected[row.OracleID]
		if !exists || preferredDeckPrinting(row, old, states) {
			selected[row.OracleID] = row
		}
	}
	ids := make([]string, 0, len(oracles))
	for _, oracle := range oracles {
		row, ok := selected[oracle]
		if !ok {
			return nil, &missingDeckOracleError{OracleID: oracle}
		}
		ids = append(ids, row.UUID)
	}
	return ids, nil
}

func preferredDeckPrinting(a, b model.DeckPrinting, states map[string]model.DeckPrintingState) bool {
	pa, pb := printingPriority(states[a.UUID]), printingPriority(states[b.UUID])
	if pa != pb {
		return pa < pb
	}
	if a.ReleasedAt == nil || b.ReleasedAt == nil {
		if (a.ReleasedAt == nil) != (b.ReleasedAt == nil) {
			return a.ReleasedAt != nil
		}
	} else if !a.ReleasedAt.Equal(*b.ReleasedAt) {
		return a.ReleasedAt.After(*b.ReleasedAt)
	}
	return a.UUID < b.UUID
}

func printingPriority(state model.DeckPrintingState) int {
	if state.Owned {
		return 1
	}
	if state.Included {
		return 2
	}
	return 3
}
