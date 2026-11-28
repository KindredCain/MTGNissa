package model

// SearchParams contains the global query text and optional continuation cursor.
type SearchParams struct {
	Query  string
	Cursor string
}

// SearchCondition is one validated predicate on the current printing and face.
type SearchCondition struct {
	Field      string
	Operator   string
	Value      string
	ValueField string
	Quoted     bool
	ColorMask  uint64
	ColorCount *uint64
	Multicolor bool
}

// SearchExpression combines printing predicates with conjunction or disjunction.
type SearchExpression struct {
	Kind      string
	Condition SearchCondition
	Left      *SearchExpression
	Right     *SearchExpression
}

// SearchQuery records whether the complete input was parsed or treated as a literal name.
type SearchQuery struct {
	Input         string
	Mode          string
	ExecutedQuery string
	Expression    *SearchExpression
}

// SearchCard contains only the entry, display name, and images needed by search tiles.
type SearchCard struct {
	PrintingUUID string
	DisplayName  string
	Images       CardImages
}

// SearchPage contains hydrated printing matches and an optional continuation cursor.
type SearchPage struct {
	Input         string
	Mode          string
	ExecutedQuery string
	Items         []SearchCard
	NextCursor    *string
}
