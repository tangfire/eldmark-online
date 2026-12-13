package progress_test

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"eldmark/platform/internal/gamedata"
	"eldmark/platform/internal/jsonx"
	"eldmark/platform/internal/progress"
)

// The cases it shares with test_character_appearance.gd (progression.md §7.2). Go tests run in the
// package directory.
const sharedAppearanceCases = "../../../tests/fixtures/progression/appearance_cases.json"

type appearanceCase struct {
	Case       string `json:"case"`
	Realm      int16  `json:"realm"`
	RaceID     string `json:"race_id"`
	Appearance string `json:"appearance"`
	Valid      bool   `json:"valid"`
}

func embedded(t testing.TB) *progress.Rules {
	t.Helper()
	r, err := progress.LoadRules(gamedata.Raw())
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// valid applies the rule to arbitrary bytes, as the platform does with the API's base64: anything
// that is not 8 B is not valid.
func valid(r *progress.Rules, realm int16, raceID string, b []byte) bool {
	if len(b) != 8 {
		return false
	}
	return r.ValidAppearance(realm, raceID, [8]byte(b))
}

func TestSharedAppearanceCasesWithGodot(t *testing.T) {
	data, err := os.ReadFile(sharedAppearanceCases)
	if err != nil {
		t.Fatal(err)
	}
	var cases []appearanceCase
	if err := jsonx.DecodeBytes(data, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) < 30 {
		t.Fatalf("only %d cases", len(cases))
	}
	r := embedded(t)
	validCount := 0
	for _, c := range cases {
		b, err := base64.StdEncoding.DecodeString(c.Appearance)
		if err != nil {
			t.Errorf("%s: %q is not base64: %v", c.Case, c.Appearance, err)
			continue
		}
		if got := valid(r, c.Realm, c.RaceID, b); got != c.Valid {
			t.Errorf("case \"%s\" (%s, realm %d, %s): %v, expected %v", c.Case, c.Appearance, c.Realm, c.RaceID, got, c.Valid)
		}
		if c.Valid {
			validCount++
		}
	}
	if validCount < 5 || validCount == len(cases) {
		t.Errorf("%d valid cases out of %d: both kinds are needed", validCount, len(cases))
	}
}

// The body rule with a two-body rule set (the repository's own has only one), the same as the
// test catalog in test_character_appearance.gd.
func TestPartOfAnotherBody(t *testing.T) {
	r := twoBodyRules(t)
	cases := []struct {
		name  string
		b     [8]byte
		valid bool
	}{
		{"cuerpo 0 con sus piezas", [8]byte{1, 0, 0, 1, 1, 0, 0, 0}, true},
		{"cabeza del cuerpo 1 con el cuerpo 0", [8]byte{1, 0, 1, 1, 1, 0, 0, 0}, false},
		{"cuerpo 1 con su cabeza, el pelo de todos y sin barba", [8]byte{1, 1, 1, 1, 0, 0, 0, 0}, true},
		{"barba del cuerpo 0 con el cuerpo 1", [8]byte{1, 1, 1, 1, 1, 0, 0, 0}, false},
		{"marcas del cuerpo 0 con el cuerpo 1", [8]byte{1, 1, 1, 1, 0, 0, 0, 0x10}, false},
		{"marcas del cuerpo 0 con el cuerpo 0", [8]byte{1, 0, 0, 1, 1, 0, 0, 0x10}, true},
		{"sin pelo, que la raza no admite", [8]byte{1, 0, 0, 0, 1, 0, 0, 0}, false},
	}
	for _, c := range cases {
		if got := r.ValidAppearance(1, "race_test", c.b); got != c.valid {
			t.Errorf("%s: %v, expected %v", c.name, got, c.valid)
		}
	}
}

func twoBodyRules(t *testing.T) *progress.Rules {
	t.Helper()
	var top map[string]json.RawMessage
	if err := json.Unmarshal(gamedata.Raw(), &top); err != nil {
		t.Fatal(err)
	}
	top["races"] = json.RawMessage(`[{"id": "race_test", "realm": 1, "allows_no_hair": false,
		"allows_no_beard": true, "bodies": [0, 1], "heads": [0, 1], "hairs": [0], "beards": [0], "marks": [0],
		"skin_tones": [0], "hair_colors": [0], "eye_colors": [0]}]`)
	top["appearance"] = json.RawMessage(`{"body_count": 2, "heads": [{"id": "head_a", "bodies": [0]},
		{"id": "head_b", "bodies": [1]}], "hairs": [{"id": "hair_any", "bodies": []}],
		"beards": [{"id": "beard_a", "bodies": [0]}], "marks": [{"id": "marks_a", "bodies": [0]}],
		"skin_tone_count": 1, "hair_color_count": 1, "eye_color_count": 1}`)
	raw, err := json.Marshal(top)
	if err != nil {
		t.Fatal(err)
	}
	r, err := progress.LoadRules(raw)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// The embedded rules are Godot's: three races in catalog order, the curve from §6.1 and the
// values from §4.1, §5.1 and §5.3.
func TestEmbeddedRules(t *testing.T) {
	r := embedded(t)
	wantRaces := []struct {
		id    string
		realm int16
	}{{"race_vardheim", 1}, {"race_solmarch", 2}, {"race_askarra", 3}}
	if len(r.Races) != len(wantRaces) {
		t.Fatalf("%d races, expected %d", len(r.Races), len(wantRaces))
	}
	for i, w := range wantRaces {
		if r.Races[i].ID != w.id || r.Races[i].Realm != w.realm || r.RaceIndex(w.id) != i {
			t.Errorf("race %d: %+v, expected %s of realm %d", i, r.Races[i], w.id, w.realm)
		}
	}
	if r.RaceIndex("race_elf") != -1 {
		t.Error("RaceIndex of a race that does not exist")
	}
	if r.LevelCurve.LevelCap != 60 || len(r.LevelCurve.XPToNext) != 59 {
		t.Fatalf("curve: cap %d with %d values", r.LevelCurve.LevelCap, len(r.LevelCurve.XPToNext))
	}
	for level, want := range map[int]int64{1: 0, 2: 800, 6: 11470, 11: 37450, 21: 136880, 40: 538330, 60: 1327360, 61: 1327360, 0: 0} {
		if got := r.TotalTo(level); got != want {
			t.Errorf("TotalTo(%d) = %d, expected %d", level, got, want)
		}
	}
	for level := 1; level <= 60; level++ {
		if got := r.LevelFor(r.TotalTo(level)); got != level {
			t.Errorf("LevelFor(TotalTo(%d)) = %d", level, got)
		}
		if level > 1 {
			if got := r.LevelFor(r.TotalTo(level) - 1); got != level-1 {
				t.Errorf("LevelFor(TotalTo(%d) - 1) = %d", level, got)
			}
		}
	}
	if r.LevelFor(12345) != 6 || r.LevelFor(-1) != 1 || r.LevelFor(1<<40) != 60 {
		t.Errorf("LevelFor: 12345 -> %d, -1 -> %d, 2^40 -> %d", r.LevelFor(12345), r.LevelFor(-1), r.LevelFor(1<<40))
	}
	if len(r.Currencies) != 2 || r.Currencies[0].Cap != 1_000_000_000 || r.Currencies[1].ID != "merits" {
		t.Errorf("currencies: %+v", r.Currencies)
	}
	if r.Reasons.Codes["reversal"] != 128 || r.Reasons.OpKinds["gm"] != 4 || r.Reasons.Ranges.Sink.Min != 64 {
		t.Errorf("reasons: %+v", r.Reasons)
	}
	if r.Containers.Bag.DefaultSlots != 30 || r.Containers.Equipment.OpenSlots != 2 || len(r.Containers.Open) != 2 {
		t.Errorf("containers: %+v", r.Containers)
	}
	if r.Combat.HealthMax != 1000 {
		t.Errorf("max health %d", r.Combat.HealthMax)
	}
}

// The objects from progression.md §2.4 and the selectable templates from abilities.md, as Godot exports them.
func TestEmbeddedItemsAndTemplates(t *testing.T) {
	r := embedded(t)
	want := []progress.Item{
		{ID: "bow_vado", Category: progress.CategoryWeapon, EquipSlot: progress.SlotWeapon, MaxStack: 1, RequiredLevel: 1},
		{ID: "potion_health", Category: progress.CategoryConsumable, EquipSlot: progress.SlotNone, MaxStack: 15, RequiredLevel: 1},
		{ID: "potion_stamina", Category: progress.CategoryConsumable, EquipSlot: progress.SlotNone, MaxStack: 15, RequiredLevel: 1},
		{ID: "sword_shield_vado", Category: progress.CategoryWeapon, EquipSlot: progress.SlotWeapon, MaxStack: 1, RequiredLevel: 1},
	}
	if len(r.Items) != len(want) {
		t.Fatalf("%d items, expected %d: %+v", len(r.Items), len(want), r.Items)
	}
	for i, w := range want {
		got, ok := r.Item(w.ID)
		if !ok || got != w || r.Items[i] != w {
			t.Errorf("item %d: %+v (Item: %+v, %v), expected %+v", i, r.Items[i], got, ok, w)
		}
	}
	if _, ok := r.Item("potion_regen"); ok {
		t.Error("Item of an item that does not exist")
	}
	if len(r.Templates) != 2 || r.Templates[0].ID != "marksman" || r.Templates[1].ID != "squire" ||
		strings.Join(r.Templates[0].Weapons, ",") != "bow_vado,sword_shield_vado" ||
		strings.Join(r.Templates[1].Weapons, ",") != "sword_shield_vado" {
		t.Errorf("templates: %+v", r.Templates)
	}
	for id, want := range map[string]bool{"marksman": true, "squire": true, "": false, "npc_guard": false, "Squire": false} {
		if got := r.SelectableTemplate(id); got != want {
			t.Errorf("SelectableTemplate(%q) = %v", id, got)
		}
	}
}

// Each byte, one by one, outside what the embedded rules allow (the same as
// test_validate_rejects_each_index_out_of_range in Godot).
func TestEachIndexOutOfRange(t *testing.T) {
	r := embedded(t)
	base := [8]byte{1, 0, 0, 1, 1, 0, 2, 1}
	if !r.ValidAppearance(1, "race_vardheim", base) {
		t.Fatal("the base is not valid")
	}
	a := r.Appearance
	// The first value that no longer exists in each byte (hair and beard go with +1).
	limits := []int{len(r.Races) + 1, a.BodyCount, len(a.Heads), len(a.Hairs) + 1, len(a.Beards) + 1,
		a.SkinToneCount, a.HairColorCount}
	for i, limit := range limits {
		for _, v := range []byte{byte(limit), 200, 255} {
			b := base
			b[i] = v
			if r.ValidAppearance(1, "race_vardheim", b) {
				t.Errorf("byte %d = %d is valid", i, v)
			}
		}
	}
	for _, v := range []byte{0x07, 0x0F, 0x11, 0xF1} {
		b := base
		b[7] = v
		if r.ValidAppearance(1, "race_vardheim", b) {
			t.Errorf("byte 7 = %#x is valid", v)
		}
	}
	for _, realm := range []int16{0, 2, 3, 4, -1} {
		if r.ValidAppearance(realm, "race_vardheim", base) {
			t.Errorf("valid in realm %d", realm)
		}
	}
}

func TestLoadRulesRejectsBrokenFiles(t *testing.T) {
	// mutate returns the embedded file with a change made to its JSON.
	mutate := func(change func(m map[string]any)) []byte {
		var m map[string]any
		if err := json.Unmarshal(gamedata.Raw(), &m); err != nil {
			t.Fatal(err)
		}
		change(m)
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	obj := func(m map[string]any, path ...any) map[string]any {
		var v any = m
		for _, p := range path {
			switch k := p.(type) {
			case string:
				v = v.(map[string]any)[k]
			case int:
				v = v.([]any)[k]
			}
		}
		return v.(map[string]any)
	}
	cases := map[string][]byte{
		"no es JSON":           []byte(`{`),
		"sin races":            mutate(func(m map[string]any) { delete(m, "races") }),
		"sin appearance":       mutate(func(m map[string]any) { delete(m, "appearance") }),
		"sin level_curve":      mutate(func(m map[string]any) { delete(m, "level_curve") }),
		"sin currencies":       mutate(func(m map[string]any) { delete(m, "currencies") }),
		"sin reasons":          mutate(func(m map[string]any) { delete(m, "reasons") }),
		"sin containers":       mutate(func(m map[string]any) { delete(m, "containers") }),
		"sin combat":           mutate(func(m map[string]any) { delete(m, "combat") }),
		"campo desconocido":    mutate(func(m map[string]any) { obj(m, "races", 0)["allows_no_mustache"] = true }),
		"tipo que no casa":     mutate(func(m map[string]any) { obj(m, "races", 0)["realm"] = "vardheim" }),
		"reino 4":              mutate(func(m map[string]any) { obj(m, "races", 2)["realm"] = 4 }),
		"raza repetida":        mutate(func(m map[string]any) { obj(m, "races", 2)["id"] = "race_vardheim" }),
		"índice que no existe": mutate(func(m map[string]any) { obj(m, "races", 0)["skin_tones"] = []int{99} }),
		"índice repetido":      mutate(func(m map[string]any) { obj(m, "races", 0)["skin_tones"] = []int{0, 0} }),
		"raza sin ojos":        mutate(func(m map[string]any) { obj(m, "races", 1)["eye_colors"] = []int{} }),
		"curva corta":          mutate(func(m map[string]any) { obj(m, "level_curve")["level_cap"] = 61 }),
		"tope 61 con 60 valores": mutate(func(m map[string]any) {
			c := obj(m, "level_curve")
			c["level_cap"] = 61
			c["xp_to_next"] = append(c["xp_to_next"].([]any), 50000.0)
		}),
		"curva con un 0": mutate(func(m map[string]any) {
			obj(m, "level_curve")["xp_to_next"].([]any)[3] = 0
		}),
		"17 colores de ojos": mutate(func(m map[string]any) { obj(m, "appearance")["eye_color_count"] = 17 }),
		"sin cuerpos":        mutate(func(m map[string]any) { obj(m, "appearance")["body_count"] = 0 }),
		"pieza de un cuerpo que no existe": mutate(func(m map[string]any) {
			obj(m, "appearance", "hairs", 0)["bodies"] = []int{7}
		}),
		"id de pieza con mayúsculas": mutate(func(m map[string]any) { obj(m, "appearance", "heads", 0)["id"] = "Head" }),
		"sin pelo compatible y sin allows_no_hair": mutate(func(m map[string]any) {
			obj(m, "appearance")["body_count"] = 2
			obj(m, "appearance", "hairs", 0)["bodies"] = []int{1}
		}),
		"moneda repetida":       mutate(func(m map[string]any) { obj(m, "currencies", 1)["code"] = 1 }),
		"sin monedas":           mutate(func(m map[string]any) { m["currencies"] = []any{} }),
		"motivo fuera de rango": mutate(func(m map[string]any) { obj(m, "reasons", "codes")["reversal"] = 300 }),
		"rangos al revés":       mutate(func(m map[string]any) { obj(m, "reasons", "ranges", "sink")["min"] = 10 }),
		"bolsa vacía":           mutate(func(m map[string]any) { obj(m, "containers", "bag")["default_slots"] = 0 }),
		"vida 0":                mutate(func(m map[string]any) { obj(m, "combat")["health_max"] = 0 }),
		"sin items":             mutate(func(m map[string]any) { delete(m, "items") }),
		"sin starter_templates": mutate(func(m map[string]any) { delete(m, "starter_templates") }),
		"items vacía":           mutate(func(m map[string]any) { m["items"] = []any{} }),
		"objeto con un campo desconocido": mutate(func(m map[string]any) {
			obj(m, "items", 0)["camp_refill"] = 3
		}),
		"id de objeto corto":   mutate(func(m map[string]any) { obj(m, "items", 0)["id"] = "bo" }),
		"objeto repetido":      mutate(func(m map[string]any) { obj(m, "items", 1)["id"] = "bow_vado" }),
		"objetos desordenados": mutate(func(m map[string]any) { obj(m, "items", 0)["id"] = "zzz_bow" }),
		"categoría 7":          mutate(func(m map[string]any) { obj(m, "items", 1)["category"] = 7 }),
		"categoría 0":          mutate(func(m map[string]any) { obj(m, "items", 1)["category"] = 0 }),
		"ranura 7":             mutate(func(m map[string]any) { obj(m, "items", 0)["equip_slot"] = 7 }),
		"arma sin ranura":      mutate(func(m map[string]any) { obj(m, "items", 0)["equip_slot"] = 0 }),
		"poción equipable":     mutate(func(m map[string]any) { obj(m, "items", 1)["equip_slot"] = 1 }),
		"armadura en el arma": mutate(func(m map[string]any) {
			obj(m, "items", 0)["category"] = 2
		}),
		"pila 1000":            mutate(func(m map[string]any) { obj(m, "items", 1)["max_stack"] = 1000 }),
		"pila 0":               mutate(func(m map[string]any) { obj(m, "items", 1)["max_stack"] = 0 }),
		"arma apilable":        mutate(func(m map[string]any) { obj(m, "items", 0)["max_stack"] = 2 }),
		"durabilidad apilable": mutate(func(m map[string]any) { obj(m, "items", 1)["has_durability"] = true }),
		"nivel 61":             mutate(func(m map[string]any) { obj(m, "items", 1)["required_level"] = 61 }),
		"nivel 0":              mutate(func(m map[string]any) { obj(m, "items", 1)["required_level"] = 0 }),
		"plantilla repetida":   mutate(func(m map[string]any) { obj(m, "starter_templates", 1)["id"] = "marksman" }),
		"plantilla sin armas":  mutate(func(m map[string]any) { obj(m, "starter_templates", 1)["weapons"] = []any{} }),
		"plantilla con tres armas": mutate(func(m map[string]any) {
			obj(m, "starter_templates", 1)["weapons"] = []any{"bow_vado", "bow_vado", "sword_shield_vado"}
		}),
		"plantilla con un arma sin objeto": mutate(func(m map[string]any) {
			obj(m, "starter_templates", 1)["weapons"] = []any{""}
		}),
		"plantilla con una poción": mutate(func(m map[string]any) {
			obj(m, "starter_templates", 1)["weapons"] = []any{"potion_health"}
		}),
		"plantilla con un id que no vale": mutate(func(m map[string]any) { obj(m, "starter_templates", 0)["id"] = "Marksman" }),
	}
	for name, text := range cases {
		_, err := progress.LoadRules(text)
		if err == nil {
			t.Errorf("%s: expected an error", name)
			continue
		}
		t.Logf("%s: %v", name, strings.ReplaceAll(err.Error(), "\n", " | "))
	}
	// Sections that this package does not read (those from platform.md, those of later phases) do not interfere.
	if _, err := progress.LoadRules(mutate(func(m map[string]any) { m["vendors"] = []any{map[string]any{"id": "x"}} })); err != nil {
		t.Errorf("one more section should not break anything: %v", err)
	}
	// With no selectable templates the file is valid (no creation would pass P7's validation).
	if _, err := progress.LoadRules(mutate(func(m map[string]any) { m["starter_templates"] = []any{} })); err != nil {
		t.Errorf("empty starter_templates: %v", err)
	}
	if _, err := progress.LoadRules(mutate(func(map[string]any) {})); err != nil {
		t.Errorf("the file passed through map[string]any is still valid: %v", err)
	}
}
