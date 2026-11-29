package cardimage

import (
	"strings"

	"mtgnissa/internal/config"
	"mtgnissa/internal/model"
)

// Builder resolves ordered image candidates without fetching external resources.
// Its zero value uses only Scryfall.
type Builder struct {
	settings config.CardImages
}

// New creates an image builder from source switches; source priority is fixed by URLs.
func New(settings config.CardImages) Builder {
	return Builder{settings: settings}
}

// URLs builds one face's candidates and always places Scryfall last when an ID is available.
// sourceID identifies the base printing; imageID identifies the selected language image.
func (b Builder) URLs(sourceID, imageID, side string) []string {
	urls := make([]string, 0, 3)
	if side != "front" && side != "back" {
		return urls
	}
	sourceID, imageID = normalizedID(sourceID), normalizedID(imageID)
	if imageID == "" {
		imageID = sourceID
	}
	if b.settings.MTGCHEnabled {
		urls = append(urls, mtgchURLs(sourceID, imageID, side)...)
	}
	return append(urls, scryfallURLs(imageID, side)...)
}

func mtgchURLs(sourceID, imageID, side string) []string {
	urls := make([]string, 0, 2)
	// The Chinese library is keyed by the base printing, regardless of its selected language.
	if sourceID != "" {
		urls = append(urls, "https://images.mtgch.com/zhs/normal/"+imagePath(sourceID, side)+".webp")
	}
	baseID := sourceID
	if baseID == "" {
		baseID = imageID
	}
	if baseID != "" {
		urls = append(urls, "https://images.mtgch.com/sf/normal/"+imagePath(baseID, side)+".webp")
	}
	return urls
}

func scryfallURLs(imageID, side string) []string {
	if imageID == "" {
		return []string{}
	}
	return []string{"https://cards.scryfall.io/normal/" + imagePath(imageID, side) + ".jpg"}
}

func normalizedID(id string) string {
	id = strings.ToLower(strings.TrimSpace(id))
	if !model.ValidUUID(id) {
		return ""
	}
	return id
}

func imagePath(id, side string) string {
	return side + "/" + id[:1] + "/" + id[1:2] + "/" + id
}
