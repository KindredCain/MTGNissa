package store

import (
	"fmt"

	"github.com/doug-martin/goqu/v9"
	"github.com/doug-martin/goqu/v9/exp"

	"mtgnissa/internal/model"
)

func searchPredicate(node *model.SearchExpression) (exp.Expression, error) {
	if node == nil {
		return nil, fmt.Errorf("missing search expression")
	}
	if node.Kind == "atom" {
		if node.Condition.Field == "name" {
			pattern := "%" + escapeLike(node.Condition.Value) + "%"
			return goqu.Or(
				goqu.L("? LIKE ? ESCAPE '='", goqu.I("p.printed_name"), pattern),
				goqu.L("? LIKE ? ESCAPE '='", goqu.I("f.flavor_name"), pattern),
			), nil
		}
		return searchCondition(node.Condition)
	}
	if node.Kind != "and" && node.Kind != "or" {
		return nil, fmt.Errorf("unknown search expression %q", node.Kind)
	}
	left, err := searchPredicate(node.Left)
	if err != nil {
		return nil, err
	}
	right, err := searchPredicate(node.Right)
	if err != nil {
		return nil, err
	}
	if node.Kind == "and" {
		return goqu.And(left, right), nil
	}
	return goqu.Or(left, right), nil
}
