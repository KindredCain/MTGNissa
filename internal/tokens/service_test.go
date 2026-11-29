package tokens

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"mtgnissa/internal/apperror"
	"mtgnissa/internal/cardimage"
	"mtgnissa/internal/config"
	"mtgnissa/internal/model"
	"mtgnissa/internal/store"
)

type storeStub struct {
	err error
}

type readerStub struct {
	kind       string
	setErr     error
	facesErr   error
	facesReads int
}

func (s storeStub) WithCardRead(context.Context, func(*store.CardTx) error) error {
	return s.err
}

func (s *readerStub) TokenSet(context.Context, string) (model.TokenSet, error) {
	return model.TokenSet{Code: "TKLD", SetType: s.kind}, s.setErr
}

func (s *readerStub) TokenFaces(context.Context, string) ([]model.TokenFace, error) {
	s.facesReads++
	return nil, s.facesErr
}

func TestOrganizeGroupsFacesAndPreservesMissingImages(t *testing.T) {
	id := "01234567-1234-1234-1234-123456789abc"
	blank := ""
	faces := []model.TokenFace{
		{UUID: "back", ScryfallID: &id, FaceIndex: 1, CollectorNumber: "20", Layout: "double_faced_token"},
		{UUID: "front", ScryfallID: &id, FaceIndex: 0, Name: "Beast", CollectorNumber: "10", Layout: "double_faced_token"},
		{UUID: "missing-b", ScryfallID: &blank, FaceIndex: -1, CollectorNumber: "2", Layout: "token"},
		{UUID: "missing-a", FaceIndex: -1, CollectorNumber: "2", Layout: "token"},
		{UUID: "suffix", FaceIndex: -1, CollectorNumber: "2a", Layout: "token"},
	}
	got := organize(faces, cardimage.Builder{})
	var ids []string
	for _, item := range got {
		ids = append(ids, item.UUID)
	}
	if !reflect.DeepEqual(ids, []string{"missing-a", "missing-b", "suffix", "front"}) {
		t.Fatalf("printing order = %v", ids)
	}
	front := got[3]
	if front.Name != "Beast" || len(front.FrontURLs) == 0 || front.FrontURLs[0] != "https://cards.scryfall.io/normal/front/0/1/"+id+".jpg" || len(front.BackURLs) == 0 || front.BackURLs[0] != "https://cards.scryfall.io/normal/back/0/1/"+id+".jpg" {
		t.Fatalf("front summary = %#v", front)
	}
	for _, item := range got[:3] {
		if len(item.FrontURLs) != 0 || len(item.BackURLs) != 0 {
			t.Fatalf("missing ID produced images: %#v", item)
		}
	}
	withMTGCH := organize(faces, cardimage.New(config.CardImages{MTGCHEnabled: true}))
	if withMTGCH[3].UUID != front.UUID || len(withMTGCH[3].FrontURLs) != 3 || len(withMTGCH[3].BackURLs) != 3 ||
		withMTGCH[3].FrontURLs[0] != "https://images.mtgch.com/zhs/normal/front/0/1/"+id+".webp" ||
		withMTGCH[3].BackURLs[2] != front.BackURLs[0] {
		t.Fatalf("Token candidates lost their identity or Scryfall fallback: %+v", withMTGCH[3])
	}
	// Query row ordering must not affect printing identity or output order.
	for i, j := 0, len(faces)-1; i < j; i, j = i+1, j-1 {
		faces[i], faces[j] = faces[j], faces[i]
	}
	if !reflect.DeepEqual(got, organize(faces, cardimage.Builder{})) {
		t.Fatal("output depends on database row order")
	}
}

func TestListValidatesSeriesBeforeReadingFaces(t *testing.T) {
	reader := &readerStub{kind: "token"}
	list, err := readList(context.Background(), reader, "TKLD", cardimage.Builder{})
	if err != nil || list.Items == nil || len(list.Items) != 0 || list.Set.Code != "TKLD" {
		t.Fatalf("empty list = %#v, error = %v", list, err)
	}
	if reader.facesReads != 1 {
		t.Fatalf("face queries=%d", reader.facesReads)
	}
	reader = &readerStub{kind: "expansion"}
	_, err = readList(context.Background(), reader, "KLD", cardimage.Builder{})
	var appErr *apperror.Error
	if !errors.As(err, &appErr) || appErr.Code != apperror.CodeValidationFailed || !reflect.DeepEqual(appErr.Details, []apperror.Detail{{Field: "set_code", Reason: "must_be_a_token_set"}}) || reader.facesReads != 0 {
		t.Fatalf("invalid series queried faces: reads=%d error=%v", reader.facesReads, err)
	}
	for _, original := range []error{errors.New("database unavailable"), context.Canceled, apperror.New(apperror.CodeSetNotFound, "set not found")} {
		reader = &readerStub{setErr: original}
		if _, err := readList(context.Background(), reader, "TKLD", cardimage.Builder{}); err != original || reader.facesReads != 0 {
			t.Fatalf("set error=%v face queries=%d", err, reader.facesReads)
		}
		reader = &readerStub{kind: "token", facesErr: original}
		if _, err := readList(context.Background(), reader, "TKLD", cardimage.Builder{}); err != original {
			t.Fatalf("face error=%v", err)
		}
	}
}

func TestListMapsErrors(t *testing.T) {
	service := &Service{}
	for _, code := range []apperror.Code{apperror.CodeSetNotFound, apperror.CodeInvalidRequest} {
		original := apperror.New(code, "safe error")
		service.store = storeStub{err: original}
		if _, err := service.List(context.Background(), "TKLD"); err != original {
			t.Fatalf("business error was changed: %v", err)
		}
	}
	service.store = storeStub{err: errors.New("private database failure")}
	_, err := service.List(context.Background(), "TKLD")
	var appErr *apperror.Error
	if !errors.As(err, &appErr) || appErr.Code != apperror.CodeDependencyUnavailable || appErr.Message != "card data is temporarily unavailable" {
		t.Fatalf("database error was not mapped safely: %v", err)
	}
}
