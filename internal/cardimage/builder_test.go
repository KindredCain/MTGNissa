package cardimage

import (
	"reflect"
	"strings"
	"testing"

	"mtgnissa/internal/config"
)

func TestCandidateSourcesAndFallback(t *testing.T) {
	const base = "3e2c5a8f-c03a-40ab-8390-ff6b5b654717"
	const printing = "01234567-1234-1234-1234-123456789abc"
	const chineseFront = "https://images.mtgch.com/zhs/normal/front/3/e/" + base + ".webp"
	const baseFront = "https://images.mtgch.com/sf/normal/front/3/e/" + base + ".webp"
	const printingFront = "https://cards.scryfall.io/normal/front/0/1/" + printing + ".jpg"
	for _, test := range []struct {
		name     string
		enabled  bool
		sourceID string
		imageID  string
		side     string
		want     []string
	}{
		{name: "disabled uses selected language", sourceID: base, imageID: printing, side: "front", want: []string{printingFront}},
		{name: "Chinese then base then selected language", enabled: true, sourceID: base, imageID: printing, side: "front", want: []string{chineseFront, baseFront, printingFront}},
		{name: "missing base skips Chinese", enabled: true, imageID: printing, side: "front", want: []string{
			"https://images.mtgch.com/sf/normal/front/0/1/" + printing + ".webp", printingFront,
		}},
		{name: "invalid base skips Chinese", enabled: true, sourceID: "invalid", imageID: printing, side: "front", want: []string{
			"https://images.mtgch.com/sf/normal/front/0/1/" + printing + ".webp", printingFront,
		}},
		{name: "missing language image uses base", enabled: true, sourceID: base, side: "front", want: []string{
			chineseFront, baseFront, "https://cards.scryfall.io/normal/front/3/e/" + base + ".jpg",
		}},
		{name: "IDs are normalized", enabled: true, sourceID: " " + strings.ToUpper(base) + " ", imageID: strings.ToUpper(printing), side: "front", want: []string{chineseFront, baseFront, printingFront}},
		{name: "all sources use the requested back", enabled: true, sourceID: base, imageID: printing, side: "back", want: []string{
			"https://images.mtgch.com/zhs/normal/back/3/e/" + base + ".webp",
			"https://images.mtgch.com/sf/normal/back/3/e/" + base + ".webp",
			"https://cards.scryfall.io/normal/back/0/1/" + printing + ".jpg",
		}},
		{name: "missing IDs", enabled: true, side: "front", want: []string{}},
		{name: "invalid IDs", enabled: true, sourceID: "../x", imageID: "not-a-uuid", side: "front", want: []string{}},
		{name: "invalid side", enabled: true, sourceID: base, imageID: printing, side: "other", want: []string{}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var builder Builder
			if test.enabled {
				builder = New(config.CardImages{MTGCHEnabled: true})
			}
			got := builder.URLs(test.sourceID, test.imageID, test.side)
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("image candidates = %v, want %v", got, test.want)
			}
		})
	}
}
