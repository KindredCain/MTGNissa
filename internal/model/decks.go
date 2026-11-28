package model

import "time"

// SavedDeck contains the persisted deck definition and its logical card entries.
type SavedDeck struct {
	ID             uint64
	Name           string
	SourceText     string
	CoverOracleID  *string
	CreatedAt      time.Time
	UpdatedAt      time.Time
	Cards          []SavedDeckCard
	ListStatistics DeckListStatistics
}

// DeckListStatistics contains saved section quantities and commander/mainboard color weights.
type DeckListStatistics struct {
	CommanderCount  uint64
	MainboardCount  uint64
	SideboardCount  uint64
	MaybeboardCount uint64
	CountedTotal    uint64
	ColorWCount     uint64
	ColorUCount     uint64
	ColorBCount     uint64
	ColorRCount     uint64
	ColorGCount     uint64
	ColorCCount     uint64
}

// SavedDeckCard describes one logical card in one real deck section.
type SavedDeckCard struct {
	Section  string
	OracleID string
	Quantity uint64
	Name     string
}

// DeckSave contains the complete editor state submitted using logical card identities.
type DeckSave struct {
	Name          string
	CoverOracleID *string
	Sections      []DeckSaveSection
}

// DeckSaveSection contains the logical card quantities submitted for one section.
type DeckSaveSection struct {
	Type  string
	Cards []DeckSaveCard
}

// DeckSaveCard identifies one logical card and its positive quantity.
type DeckSaveCard struct {
	OracleID string
	Quantity uint64
}

// DeckPersonalPrinting identifies a personal candidate; Owned is false for wishlist entries.
type DeckPersonalPrinting struct {
	UUID     string
	OracleID string
	Owned    bool
}

// DeckPersonal contains snapshot ownership, saved usage, and creation-ordered printing candidates.
type DeckPersonal struct {
	Owned              map[string]uint64
	AllQuantity        map[string]uint64
	UsingDecks         map[string]uint64
	PrintingCandidates []DeckPersonalPrinting
}

// DeckCardData combines a selected printing with the raw attributes used by decks.
type DeckCardData struct {
	Card            CardSummary
	Faces           []CardFace
	ProducedMana    []string
	OracleTags      []string
	CommanderLeader bool
}

// DeckCardStatistics contains authoritative, unweighted properties for editor statistics.
type DeckCardStatistics struct {
	CMC            float64
	ManaCost       *string
	Colors         []string
	ProducedMana   []string
	TypeGroups     []string
	OracleTags     []string
	IsLand         bool
	CanBeCommander bool
}

// DeckCardException describes the priority shortage or shared usage of a logical card.
type DeckCardException struct {
	Type            string
	MissingQuantity uint64
}

// DeckExceptionTotals counts distinct affected cards and their aggregate missing quantities.
type DeckExceptionTotals struct {
	DistinctCards   uint64
	MissingQuantity uint64
}

// DeckEditCardContext supplies one resolved printing and stable personal editing baselines.
type DeckEditCardContext struct {
	Card               CardSummary
	Faces              []CardFace
	TypeGroup          string
	OwnedQuantity      uint64
	OtherDecksQuantity uint64
	OtherDecksCount    uint64
	Statistics         DeckCardStatistics
}

// DeckCard is one saved section entry with its display and personal card context.
type DeckCard struct {
	Context          DeckEditCardContext
	Quantity         uint64
	AllDecksQuantity uint64
	UsingDecks       uint64
	Exception        *DeckCardException
}

// DeckSection contains one of the four fixed saved deck sections.
type DeckSection struct {
	Type     string
	Quantity uint64
	Cards    []DeckCard
}

// DeckSummary reports counted ownership and independent exception totals.
type DeckSummary struct {
	CountedTotal   uint64
	CollectionRate float64
	Shortage       DeckExceptionTotals
	DeckUsage      DeckExceptionTotals
}

// DeckDetail contains the saved deck, its selected cover, and all four sections.
type DeckDetail struct {
	ID            uint64
	Name          string
	SourceText    string
	CoverOracleID *string
	CreatedAt     time.Time
	UpdatedAt     time.Time
	Sections      []DeckSection
	Summary       DeckSummary
}

// DeckListParams contains normalized deck name filters, ordering, and cursor.
type DeckListParams struct {
	Query  string
	Sort   string
	Cursor string
}

// DeckListItem contains a saved deck's cover and weighted list statistics.
type DeckListItem struct {
	ID                uint64
	Name              string
	CreatedAt         time.Time
	UpdatedAt         time.Time
	CoverCard         *CardSummary
	SectionCounts     map[string]uint64
	CountedTotal      uint64
	ColorDistribution map[string]uint64
	Exception         *DeckListException
}

// DeckListException contains the highest-priority exception class in a saved deck.
type DeckListException struct {
	Type string
	DeckExceptionTotals
}

// DeckPage is a cursor batch of saved deck list items.
type DeckPage struct {
	Items      []DeckListItem
	Total      int64
	NextCursor *string
}

// DeckIdentity identifies the authoritative resource returned by create or copy.
type DeckIdentity struct {
	ID   uint64
	Name string
}

// DeckSearchParams contains the printed name query, match mode, and continuation cursor.
type DeckSearchParams struct {
	Query  string
	Exact  bool
	Cursor string
}

// DeckCandidate is the identity and display name of a matched printing.
type DeckCandidate struct {
	PrintingUUID string
	OracleID     string
	DisplayName  string
}

// DeckCandidatePage contains printing search results, including repeated logical cards.
type DeckCandidatePage struct {
	Items      []DeckCandidate
	NextCursor *string
}

// DeckName links a matched English name to its canonical name and optional Oracle identity.
type DeckName struct {
	MatchedName     string
	Name            string
	OracleID        *string
	CommanderLeader bool
}

// ParsedDeckCard contains a resolved logical identity, canonical name, and section quantity.
type ParsedDeckCard struct {
	OracleID string
	Name     string
	Quantity uint64
}

// ParsedDeckSection contains parsed entries for one fixed section.
type ParsedDeckSection struct {
	Type  string
	Cards []ParsedDeckCard
}

// ParsedDeck contains an optional name override and complete parsed sections.
type ParsedDeck struct {
	Name     *string
	Sections []ParsedDeckSection
}

// DeckPrinting identifies an available main-face language printing for an Oracle.
type DeckPrinting struct {
	UUID     string `db:"printing_uuid"`
	OracleID string `db:"oracle_id"`
}
