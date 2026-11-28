package httpapi

import "mtgnissa/internal/model"

type searchCardResponse struct {
	PrintingUUID string             `json:"printing_uuid"`
	DisplayName  string             `json:"display_name"`
	Images       cardImagesResponse `json:"images"`
}

type searchPageResponse struct {
	Input         string               `json:"input"`
	Mode          string               `json:"mode"`
	ExecutedQuery string               `json:"executed_query"`
	Items         []searchCardResponse `json:"items"`
	NextCursor    *string              `json:"next_cursor"`
}

func newSearchPage(page model.SearchPage) searchPageResponse {
	result := searchPageResponse{Input: page.Input, Mode: page.Mode, ExecutedQuery: page.ExecutedQuery, Items: []searchCardResponse{}, NextCursor: page.NextCursor}
	for _, card := range page.Items {
		result.Items = append(result.Items, searchCardResponse{
			PrintingUUID: card.PrintingUUID, DisplayName: card.DisplayName,
			Images: cardImagesResponse{FrontURL: card.Images.FrontURL, BackURL: card.Images.BackURL, HasDistinctBack: card.Images.BackURL != nil},
		})
	}
	return result
}
