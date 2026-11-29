// SPDX-License-Identifier: MIT
package main

import (
	"fmt"
	"strings"
	"testing"

	"motes/internal/core"
)

// seedUnrelatedMotes creates n motes on unrelated topics so the corpus is large
// enough for BM25 IDF to be meaningful. Corpus size matters: in a handful of
// motes every word is "common" and scores are tiny, which hides both real
// matches and incidental ones (STORY-BM25-001 recalibrated linking.min_score to
// the standard-BM25 scale, where a realistic corpus is needed).
// seedParagraph pads each seeded mote to a realistic length (~60 words; the
// median mote in a real project is ~50 words), because BM25 length
// normalisation is relative to the corpus average.
const seedParagraph = "Recorded for future reference: the approach was tried twice, the first attempt was too hasty, and the second attempt kept careful notes at every stage. Results varied with conditions, so keep a log, compare against earlier runs, and adjust slowly instead of changing several things at once."

func seedUnrelatedMotes(t *testing.T, mm *core.MoteManager, n int) {
	t.Helper()
	topics := []string{
		"sourdough starter hydration and bulk fermentation timing",
		"watercolor wash techniques for cloudy skies",
		"marathon taper week nutrition and carbohydrate loading",
		"beekeeping spring inspection checklist for brood frames",
		"orbital mechanics of a hohmann transfer burn",
		"jazz chord substitutions over a ii-v-i progression",
		"pottery glaze cracking caused by kiln cooling rates",
		"vegetable garden crop rotation across raised beds",
		"mountaineering crevasse rescue rope systems",
		"espresso grind size dialing for light roast beans",
		"typography kerning pairs in serif display faces",
		"aquarium nitrogen cycle and cycling a new tank",
		"bicycle drivetrain wear measured with a chain checker",
		"origami tessellation crease pattern folding order",
		"chess endgame rook and pawn lucena position",
		"bird migration stopover habitat along coastal wetlands",
		"woodworking dovetail joint layout and chisel paring",
		"fermented hot sauce brine salinity percentages",
		"astrophotography stacking calibration frames and flats",
		"textile dyeing with indigo vats and oxidation",
	}
	for i := 0; i < n; i++ {
		topic := topics[i%len(topics)]
		if _, err := mm.Create("lesson", fmt.Sprintf("Note %d: %s", i, topic), core.CreateOpts{
			Body: topic + " with practical notes number " + fmt.Sprint(i) + ". " + seedParagraph,
		}); err != nil {
			t.Fatalf("seed unrelated mote %d: %v", i, err)
		}
	}
}

// Scenario 6: a new memory sharing one incidental word with an existing one is
// not auto-linked to it, using the default linking.min_score.
func TestAppendAutoLinks_SingleIncidentalOverlapNoLink(t *testing.T) {
	root, cleanup := setupIntegrationTest(t)
	defer cleanup()
	mm := core.NewMoteManager(root)

	existing, err := mm.Create("decision", "BM25 thresholds are corpus-size adaptive", core.CreateOpts{
		Body: "The BM25 prompt context and content similarity thresholds scale with the inverse document frequency of a corpus so that small corpora and large corpora behave comparably.",
	})
	if err != nil {
		t.Fatalf("create existing: %v", err)
	}
	seedUnrelatedMotes(t, mm, 40)
	allMotes, err := mm.ReadAll()
	if err != nil {
		t.Fatalf("read all: %v", err)
	}

	newMote, err := mm.Create("lesson", "CI caching keys for module downloads", core.CreateOpts{
		Body: "Cache the module download directory keyed on the lockfile hash. Restore keys fall back to the previous cache. Do not raise the threshold for cache size without checking runner disk quota.",
	})
	if err != nil {
		t.Fatalf("create new: %v", err)
	}
	allMotes = append(allMotes, newMote)

	cfg := core.DefaultConfig()
	if err := appendAutoLinks(mm, newMote, allMotes, cfg); err != nil {
		t.Fatalf("appendAutoLinks: %v", err)
	}
	if strings.Contains(newMote.Body, "[["+existing.ID+"]]") {
		t.Errorf("incidental single-word overlap ('threshold') produced an auto-link: %s", newMote.Body)
	}
}

// A genuinely related memory is still linked at the default linking.min_score.
func TestAppendAutoLinks_RelatedMoteStillLinks(t *testing.T) {
	root, cleanup := setupIntegrationTest(t)
	defer cleanup()
	mm := core.NewMoteManager(root)

	existing, err := mm.Create("decision", "BM25 thresholds are corpus-size adaptive", core.CreateOpts{
		Body: "The BM25 prompt context and content similarity thresholds scale with the inverse document frequency of a corpus so that small corpora and large corpora behave comparably.",
	})
	if err != nil {
		t.Fatalf("create existing: %v", err)
	}
	seedUnrelatedMotes(t, mm, 40)
	allMotes, _ := mm.ReadAll()

	newMote, err := mm.Create("lesson", "Recalibrating BM25 thresholds after the formula fix", core.CreateOpts{
		Body: "After fixing BM25 length normalisation the prompt context threshold and content similarity threshold need recalibrating against the document frequency of the corpus.",
	})
	if err != nil {
		t.Fatalf("create new: %v", err)
	}
	allMotes = append(allMotes, newMote)

	if err := appendAutoLinks(mm, newMote, allMotes, core.DefaultConfig()); err != nil {
		t.Fatalf("appendAutoLinks: %v", err)
	}
	if !strings.Contains(newMote.Body, "[["+existing.ID+"]]") {
		t.Errorf("related mote should be auto-linked, body: %s", newMote.Body)
	}
}

// motes-Tdn7s531x5skd4m9h: linking.min_score is adaptive. In a 4-mote project a
// loosely related memory (BM25 score ~2, under the old fixed 6.0 but over the
// adaptive ~1.3) links; an explicit non-default min_score is still honoured.
func TestAppendAutoLinks_AdaptiveSmallProjectLinks(t *testing.T) {
	root, cleanup := setupIntegrationTest(t)
	defer cleanup()
	mm := core.NewMoteManager(root)

	existing, err := mm.Create("decision", "Cache invalidation strategy", core.CreateOpts{
		Body: "Decided on write-through invalidation and short TTLs.",
	})
	if err != nil {
		t.Fatal(err)
	}
	seedUnrelatedMotes(t, mm, 2)
	newMote, err := mm.Create("lesson", "Notes about caching", core.CreateOpts{
		Body: "Invalidation on write fixed stale logins.",
	})
	if err != nil {
		t.Fatal(err)
	}
	all, _ := mm.ReadAll()
	if len(all) != 4 {
		t.Fatalf("corpus = %d motes, want 4", len(all))
	}

	strict := core.DefaultConfig()
	strict.Linking.MinScore = 50
	blocked := *newMote
	if err := appendAutoLinks(mm, &blocked, all, strict); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(blocked.Body, "[["+existing.ID+"]]") {
		t.Errorf("explicit min_score=50 should block the link: %s", blocked.Body)
	}

	if err := appendAutoLinks(mm, newMote, all, core.DefaultConfig()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(newMote.Body, "[["+existing.ID+"]]") {
		t.Errorf("related mote should auto-link in a 4-mote project, body: %s", newMote.Body)
	}
}

// A single incidental shared word never links, at N=50 and N=550.
func TestAppendAutoLinks_AdaptiveSingleWordNeverLinks(t *testing.T) {
	for _, n := range []int{50, 550} {
		t.Run(fmt.Sprintf("N=%d", n), func(t *testing.T) {
			root, cleanup := setupIntegrationTest(t)
			defer cleanup()
			mm := core.NewMoteManager(root)
			rare, err := mm.Create("decision", "Quokka habitat survey", core.CreateOpts{
				Body: "Zanzibar quokka census notes. " + seedParagraph,
			})
			if err != nil {
				t.Fatal(err)
			}
			seedUnrelatedMotes(t, mm, n-2)
			newMote, err := mm.Create("lesson", "Storage planning", core.CreateOpts{
				Body: "Zanzibar is the only word shared with anything else here. " + seedParagraph,
			})
			if err != nil {
				t.Fatal(err)
			}
			all, _ := mm.ReadAll()
			if len(all) != n {
				t.Fatalf("corpus = %d motes, want %d", len(all), n)
			}
			if err := appendAutoLinks(mm, newMote, all, core.DefaultConfig()); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(newMote.Body, "[["+rare.ID+"]]") {
				t.Errorf("single shared word linked at N=%d: %s", n, newMote.Body)
			}
		})
	}
}
