//go:build unix

package backend

import (
	"bytes"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestProfileMemberInspectionFindsOlderEvidenceAndUngroupsWithoutLoss(t *testing.T) {
	store := fixtureProfileStore(t)
	older, newer := similarityIdentity("older member"), similarityIdentity("busy member")
	for _, identity := range []Object{older, newer} {
		if err := observeProfile(store, identity, similarityDescription("Tests", "same-package", "go:tests")); err != nil {
			t.Fatal(err)
		}
	}
	now := float64(time.Now().Unix())
	recordProfile(t, store, "older-success", older, 4*GiB, 3, true, profileZero(), now-100)
	recordProfile(t, store, "older-incomplete", older, 6*GiB, 4, false, nil, now-99)
	for i := 0; i < 35; i++ {
		recordProfile(t, store, fmt.Sprintf("busy-%d", i), newer, GiB, 1, true, profileZero(), now-float64(i))
	}
	_, match, err := readProfile(store, older, "fixture-machine")
	if err != nil {
		t.Fatal(err)
	}
	id := text(match["id"])
	before, err := store.Detail(id, "")
	if err != nil {
		t.Fatal(err)
	}
	if !before.Truncated.Runs {
		t.Fatal("Fixture must overflow the group run limit")
	}
	for _, row := range before.Runs {
		if row.Family == older["family"] {
			t.Fatal("Fixture did not hide older member from group history")
		}
	}
	dbBefore, err := os.ReadFile(store.path)
	if err != nil {
		t.Fatal(err)
	}
	inspected, err := store.Inspect(id, "", ProfileDetailOptions{Family: text(older["family"]), MemberLimit: 256})
	if err != nil {
		t.Fatal(err)
	}
	members, runs := inspected.Members, inspected.Runs
	if len(members) != 1 || len(runs) != 2 || inspected.InspectedFamily != older["family"] || !reflect.DeepEqual(inspected.Profile, before.Profile) {
		t.Fatal("Member inspection did not isolate complete evidence", inspected)
	}
	measurements := members[0].Measurements
	if measurements.SuccessCount != 1 || measurements.IncompleteCount != 1 || measurements.PeakMemoryBytes != 6*GiB || measurements.VariantCount != 1 {
		t.Fatal("Member summary borrowed sibling measurements", measurements)
	}
	families := []string{}
	for _, variant := range inspected.Variants {
		families = append(families, variant.Family)
	}
	for _, run := range runs {
		families = append(families, run.Family)
	}
	for _, family := range families {
		if family != older["family"] {
			t.Fatal("Sibling evidence leaked into inspection", family)
		}
	}
	if _, err = store.Inspect(id, "", ProfileDetailOptions{Family: strings.Repeat("e", 64), MemberLimit: 256}); err == nil {
		t.Fatal("Accepted a family outside this group")
	}
	dbAfter, err := os.ReadFile(store.path)
	if err != nil || !bytes.Equal(dbBefore, dbAfter) {
		t.Fatal("Inspection wrote to the learning database", err)
	}
	revision, _ := store.Revision()
	separated, err := store.Split(id, text(older["family"]), revision)
	if err != nil {
		t.Fatal(err)
	}
	after, err := store.Detail(separated, "")
	if err != nil {
		t.Fatal(err)
	}
	remaining, err := store.Detail(id, "")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(after.Runs, inspected.Runs) || !reflect.DeepEqual(after.Variants, inspected.Variants) || remaining.Profile.SuccessCount != 35 {
		t.Fatal("Ungrouping lost or reassigned evidence", after, remaining)
	}
	for _, identity := range []Object{older, newer} {
		if err = observeProfile(store, identity, similarityDescription("Tests again", "same-package", "go:tests")); err != nil {
			t.Fatal(err)
		}
	}
	_, a, _ := readProfile(store, older, "fixture-machine")
	_, b, _ := readProfile(store, newer, "fixture-machine")
	if a["id"] == b["id"] {
		t.Fatal("Automatic grouping undid mismatch correction")
	}
}

func TestProfileMemberPagesSearchAllMembersAndRetainOwnStats(t *testing.T) {
	group := &profileGroup{}
	for i := 0; i < 300; i++ {
		family := fmt.Sprintf("%064x", i)
		group.members = append(group.members, Object{"family": family, "title": fmt.Sprintf("Task %03d", i), "project": "fixture", "executable": "go"})
	}
	last := text(group.members[299]["family"])
	group.envelopes = []Object{{"family": last, "variant": strings.Repeat("a", 64), "memory": 7 * GiB, "cpu": 2, "sampled": 123.0}}
	page, info, err := profileMemberPage(group, ProfileDetailOptions{MemberOffset: 256, MemberLimit: 256})
	if err != nil || len(page) != 44 || info.Total != 300 || page[43].Measurements.PeakMemoryBytes != 7*GiB || page[43].Measurements.SuccessCount != 0 {
		t.Fatal("Paged members lost retained peaks or invented runs", page, info, err)
	}
	page, info, err = profileMemberPage(group, ProfileDetailOptions{MemberQuery: "tASK 299", MemberLimit: 256})
	if err != nil || len(page) != 1 || page[0].Family != last || info.Total != 1 {
		t.Fatal("Search only searched visible members", page, info, err)
	}
}

func TestProfileMemberSearchFoldsDecomposedText(t *testing.T) {
	group := &profileGroup{members: []Object{{"family": strings.Repeat("a", 64), "title": "Caf\u00e9 build", "project": "fixture", "executable": "go"}}}
	page, info, err := profileMemberPage(group, ProfileDetailOptions{MemberQuery: "CAFE\u0301", MemberLimit: 256})
	if err != nil || len(page) != 1 || info.Total != 1 {
		t.Fatal("A decomposed member search missed a precomposed member", page, info, err)
	}
}

func TestProfileMemberCLIRejectsInvalidInspectionOptions(t *testing.T) {
	gate := testGate(t)
	for _, args := range [][]string{
		{"--family", "invalid"}, {"--family", strings.Repeat("a", 64), "--members-query", "query"}, {"--members-limit", "257"},
		{"--members-offset", "-1"}, {"--members-query", "bad\nquery"}, {"--members-query", "x", "--members-query", "y"}, {"--members-limit"},
	} {
		var output, stderr bytes.Buffer
		command := append([]string{"show", strings.Repeat("a", 64)}, args...)
		if code := LearningCLI(gate, command, strings.NewReader(""), &output, &stderr); code != 125 {
			t.Fatal("Invalid inspection accepted", command, output.String())
		}
	}
}
