package appdata

import "time"

// DeckSection identifies the functional section containing a card in a deck.
type DeckSection string

const (
	DeckSectionMainboard  DeckSection = "mainboard"
	DeckSectionSideboard  DeckSection = "sideboard"
	DeckSectionCommander  DeckSection = "commander"
	DeckSectionMaybeboard DeckSection = "maybeboard"
)

// ActionType identifies the collection, wishlist, or deck operation being recorded.
type ActionType uint8

const (
	ActionAddCard ActionType = iota + 1
	ActionRemoveCard
	ActionAddWishlist
	ActionRemoveWishlist
	ActionCreateDeck
	ActionDeleteDeck
	ActionCopyDeck
	ActionModifyDeck
)

// FinishKind identifies the physical finish of a card involved in an operation.
type FinishKind uint8

const (
	FinishNormal FinishKind = iota + 1
	FinishFoil
)

// CardPrintRef stores a main-face language-print identity and its personal-list query metadata.
type CardPrintRef struct {
	PrintingUUID     string     `db:"printing_uuid"`
	OracleID         *string    `db:"oracle_id"`
	SetCode          string     `db:"set_code"`
	CollectorNumber  string     `db:"collector_number"`
	CollectorSortKey []byte     `db:"collector_sort_key"`
	Lang             string     `db:"lang"`
	Name             string     `db:"name"`
	ColorsMask       uint64     `db:"colors_mask"`
	CMC              float64    `db:"cmc"`
	Rarity           string     `db:"rarity"`
	ReleasedAt       *time.Time `db:"released_at"`
	SetReleasedAt    *time.Time `db:"set_released_at"`
	IsReal           bool       `db:"is_real"`
	CreatedAt        time.Time  `db:"created_at"`
	LastVerifiedAt   time.Time  `db:"last_verified_at"`
}

// CollectionItem stores owned normal and foil quantities for one card print.
type CollectionItem struct {
	PrintingUUID   string    `db:"printing_uuid"`
	NormalQuantity uint32    `db:"normal_quantity"`
	FoilQuantity   uint32    `db:"foil_quantity"`
	CreatedAt      time.Time `db:"created_at"`
	UpdatedAt      time.Time `db:"updated_at"`
}

// WishlistItem records when a card print was added to the wishlist.
type WishlistItem struct {
	PrintingUUID string    `db:"printing_uuid"`
	CreatedAt    time.Time `db:"created_at"`
}

// Deck stores a deck definition, its cover identity, source text, and saved list statistics.
type Deck struct {
	ID              uint64    `db:"id"`
	Name            string    `db:"name"`
	SourceText      string    `db:"source_text"`
	CoverOracleID   *string   `db:"cover_oracle_id"`
	CreatedAt       time.Time `db:"created_at"`
	UpdatedAt       time.Time `db:"updated_at"`
	CommanderCount  uint64    `db:"commander_count"`
	MainboardCount  uint64    `db:"mainboard_count"`
	SideboardCount  uint64    `db:"sideboard_count"`
	MaybeboardCount uint64    `db:"maybeboard_count"`
	CountedTotal    uint64    `db:"counted_total"`
	ColorWCount     uint64    `db:"color_w_count"`
	ColorUCount     uint64    `db:"color_u_count"`
	ColorBCount     uint64    `db:"color_b_count"`
	ColorRCount     uint64    `db:"color_r_count"`
	ColorGCount     uint64    `db:"color_g_count"`
	ColorCCount     uint64    `db:"color_c_count"`
}

// DeckCard stores a card quantity and name snapshot within a deck section.
type DeckCard struct {
	DeckID       uint64      `db:"deck_id"`
	SectionType  DeckSection `db:"section_type"`
	OracleID     string      `db:"oracle_id"`
	Quantity     uint32      `db:"quantity"`
	NameSnapshot string      `db:"name_snapshot"`
}

// OperationLog records the type and time of a collection, wishlist, or deck change.
type OperationLog struct {
	ID         uint64     `db:"id"`
	ActionType ActionType `db:"action_type"`
	OccurredAt time.Time  `db:"occurred_at"`
}

// OperationCardDetail stores the card-specific snapshot and quantity change for an operation.
type OperationCardDetail struct {
	OperationID     uint64      `db:"operation_id"`
	PrintingUUID    string      `db:"printing_uuid"`
	OracleID        *string     `db:"oracle_id"`
	CardName        string      `db:"card_name"`
	SetCode         string      `db:"set_code"`
	CollectorNumber string      `db:"collector_number"`
	Lang            string      `db:"lang"`
	FinishKind      *FinishKind `db:"finish_kind"`
	QuantityDelta   *int64      `db:"quantity_delta"`
}

// OperationDeckDetail stores the deck identity and name snapshot for an operation.
type OperationDeckDetail struct {
	OperationID uint64 `db:"operation_id"`
	DeckID      uint64 `db:"deck_id"`
	DeckName    string `db:"deck_name"`
}

// Valid reports whether s names one of the four supported deck sections.
func (s DeckSection) Valid() bool {
	switch s {
	case DeckSectionMainboard, DeckSectionSideboard, DeckSectionCommander, DeckSectionMaybeboard:
		return true
	default:
		return false
	}
}

// Valid reports whether a is one of the eight persisted operation actions.
func (a ActionType) Valid() bool {
	return a >= ActionAddCard && a <= ActionModifyDeck
}

// IsCardAction reports whether the action records a collection or wishlist card snapshot.
func (a ActionType) IsCardAction() bool {
	return a >= ActionAddCard && a <= ActionRemoveWishlist
}

// IsDeckAction reports whether the action records a deck identity and name snapshot.
func (a ActionType) IsDeckAction() bool {
	return a >= ActionCreateDeck && a <= ActionModifyDeck
}

// Valid reports whether f is a supported normal or foil collection finish.
func (f FinishKind) Valid() bool {
	return f == FinishNormal || f == FinishFoil
}
