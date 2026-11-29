package cards

import (
	"context"
	"errors"
	"math"
	"reflect"
	"testing"

	"mtgnissa/internal/apperror"
	"mtgnissa/internal/model"
)

type listReaderStub struct {
	kind     string
	language *model.Language
	items    []model.CardSummary
	failure  string
	err      error
	calls    []string
}

func (s *listReaderStub) CardSet(_ context.Context, code string) (model.SetRef, string, error) {
	s.calls = append(s.calls, "set")
	if s.failure == "set" {
		return model.SetRef{}, "", s.err
	}
	return model.SetRef{Code: code}, s.kind, nil
}

func (s *listReaderStub) CardLanguage(context.Context, string) (*model.Language, error) {
	s.calls = append(s.calls, "language")
	if s.failure == "language" {
		return nil, s.err
	}
	return s.language, nil
}

func (s *listReaderStub) SetCards(context.Context, model.SetRef, model.Language, string) ([]model.CardSummary, error) {
	s.calls = append(s.calls, "cards")
	if s.failure == "cards" {
		return nil, s.err
	}
	return s.items, nil
}

func TestListValidatesSeriesAndLanguageBeforeReadingCards(t *testing.T) {
	for _, test := range []struct {
		name     string
		kind     string
		language *model.Language
		items    []model.CardSummary
		field    string
		reason   string
		calls    []string
	}{
		{name: "token_set", kind: "token", field: "set_code", reason: "must_be_a_normal_set", calls: []string{"set"}},
		{name: "unknown_language", kind: "expansion", field: "language", reason: "unknown_language", calls: []string{"set", "language"}},
		{name: "cards", kind: "expansion", language: &model.Language{Code: "en", SortOrder: 1}, items: []model.CardSummary{{PrintingUUID: "printing"}}, calls: []string{"set", "language", "cards"}},
		{name: "known_language_without_printings", kind: "expansion", language: &model.Language{Code: "ja"}, items: []model.CardSummary{}, calls: []string{"set", "language", "cards"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			reader := &listReaderStub{kind: test.kind, language: test.language, items: test.items}
			list, err := readList(context.Background(), reader, "SET", "en", "name")
			if !reflect.DeepEqual(reader.calls, test.calls) {
				t.Fatalf("queries=%v want=%v", reader.calls, test.calls)
			}
			if test.field != "" {
				var appErr *apperror.Error
				if !errors.As(err, &appErr) || appErr.Code != apperror.CodeValidationFailed || !reflect.DeepEqual(appErr.Details, []apperror.Detail{{Field: test.field, Reason: test.reason}}) {
					t.Fatalf("validation error=%v", err)
				}
			} else if err != nil || list.Set.Code != "SET" || list.Language != *test.language || !reflect.DeepEqual(list.Items, test.items) {
				t.Fatalf("list=%+v error=%v", list, err)
			}
		})
	}
}

func TestListPreservesReadErrorsAndStopsFollowingQueries(t *testing.T) {
	for _, failure := range []string{"set", "language", "cards"} {
		for _, original := range []error{errors.New("database unavailable"), context.Canceled, apperror.New(apperror.CodeSetNotFound, "set not found")} {
			reader := &listReaderStub{kind: "expansion", language: &model.Language{Code: "en"}, failure: failure, err: original}
			list, err := readList(context.Background(), reader, "SET", "en", "")
			if !errors.Is(err, original) || list.Items != nil || reader.calls[len(reader.calls)-1] != failure {
				t.Fatalf("failure=%s list=%+v calls=%v error=%v", failure, list, reader.calls, err)
			}
		}
	}
}

func TestAdjustmentDoesNotBorrowOtherFinishAndChecksBounds(t *testing.T) {
	_, err := adjustQuantity(model.Quantity{Foil: 3}, "normal", -1)
	var appErr *apperror.Error
	if !errors.As(err, &appErr) || appErr.Code != apperror.CodeCollectionUnderflow {
		t.Fatalf("underflow error=%v", err)
	}
	q, err := adjustQuantity(model.Quantity{Normal: 1, Foil: 3}, "normal", -1)
	if err != nil || q.Normal != 0 || q.Foil != 3 {
		t.Fatalf("quantity=%#v error=%v", q, err)
	}
	q, err = adjustQuantity(model.Quantity{Normal: 1}, "normal", -1)
	if err != nil || q.Normal+q.Foil != 0 {
		t.Fatalf("zero state=%#v error=%v", q, err)
	}
	if _, err := adjustQuantity(model.Quantity{Foil: math.MaxUint32}, "foil", 1); err == nil {
		t.Fatal("quantity overflow accepted")
	}
}

func TestAdjustmentRejectsInvalidParametersBeforeReading(t *testing.T) {
	service := &Service{}
	for _, test := range []struct {
		finish string
		delta  int
	}{
		{"etched", 1},
		{"", 1},
		{"normal", 0},
		{"foil", 2},
		{"normal", -2},
	} {
		_, _, err := service.Adjust(context.Background(), "printing", test.finish, test.delta, "key")
		var appErr *apperror.Error
		if !errors.As(err, &appErr) || appErr.Code != apperror.CodeValidationFailed {
			t.Fatalf("finish=%q delta=%d error=%v", test.finish, test.delta, err)
		}
	}
}

func TestDetailGroupsVersionsAndOrdersLanguages(t *testing.T) {
	current := model.CardVersionCandidate{PrintingUUID: "current-en", Set: model.SetRef{Code: "KLD"}, CollectorNumber: "163", Language: model.Language{Code: "en", SortOrder: 1}}
	translated := current
	translated.PrintingUUID, translated.Language = "current-zhs", model.Language{Code: "zhs", SortOrder: 10}
	other := current
	other.PrintingUUID, other.Set.Code = "other-en", "KLR"
	detail := buildDetail(model.CardDetailData{
		Card:     model.CardSummary{Set: current.Set, CollectorNumber: current.CollectorNumber},
		Versions: []model.CardVersionCandidate{translated, other, current},
		Tags:     []model.OracleTagLabel{{ID: "tag", Label: `draw "card"\engine`}},
	})
	if len(detail.Languages) != 2 || detail.Languages[0].PrintingUUID != current.PrintingUUID || detail.Languages[1].PrintingUUID != translated.PrintingUUID {
		t.Fatalf("current languages=%#v", detail.Languages)
	}
	if len(detail.OtherVersions) != 1 || detail.OtherVersions[0].Set.Code != "KLR" || detail.OtherVersions[0].Languages[0].PrintingUUID != other.PrintingUUID {
		t.Fatalf("other versions=%#v", detail.OtherVersions)
	}
	if len(detail.Tags) != 1 || detail.Tags[0].Query != `otag:"draw \"card\"\\engine"` {
		t.Fatalf("tags=%#v", detail.Tags)
	}
}
