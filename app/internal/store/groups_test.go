package store

import (
	"path/filepath"
	"testing"
)

func openTemp(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "relay.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func addGroup(t *testing.T, st *Store, name string) {
	t.Helper()
	if _, err := st.WDB().Exec(`insert into groups(name,display_name,ratio,listable) values(?,?,1.0,1)`, name, name); err != nil {
		t.Fatalf("insert group: %v", err)
	}
}

// reseed 清掉分类后重新播种，用来模拟「分组先入库、随后首次分类」的部署顺序。
func reseed(t *testing.T, st *Store) {
	t.Helper()
	if _, err := st.WDB().Exec(`delete from group_categories`); err != nil {
		t.Fatalf("clear categories: %v", err)
	}
	if _, err := st.WDB().Exec(`update groups set category=''`); err != nil {
		t.Fatalf("clear group category: %v", err)
	}
	if err := st.SeedGroupCategories(); err != nil {
		t.Fatalf("seed: %v", err)
	}
}

// 默认分类只在首次启动播种一次，且会把已有分组按关键词归类。
func TestSeedGroupCategoriesOnce(t *testing.T) {
	st := openTemp(t)
	addGroup(t, st, "💎 ChatGPT 【官key】")
	addGroup(t, st, "🚀 DeepSeek【官key】")
	addGroup(t, st, "Kimi 官key")
	reseed(t, st)

	cats, err := st.AllGroupCategories()
	if err != nil {
		t.Fatalf("categories: %v", err)
	}
	if len(cats) == 0 {
		t.Fatal("expect seeded categories")
	}
	groups, err := st.AllGroups()
	if err != nil {
		t.Fatalf("groups: %v", err)
	}
	want := map[string]string{
		"💎 ChatGPT 【官key】": "gpt",
		"🚀 DeepSeek【官key】": "deepseek",
		"Kimi 官key":        "other",
	}
	for _, g := range groups {
		if w, ok := want[g.Name]; ok && g.Category != w {
			t.Fatalf("group %q category = %q, want %q", g.Name, g.Category, w)
		}
	}

	// 再开一次库不应该重复播种或覆盖管理端的修改。
	if err := st.SaveGroup(Group{Name: "Kimi 官key", DisplayName: "Kimi 官key", Ratio: 1, Listable: true, Category: "gpt"}); err != nil {
		t.Fatalf("save group: %v", err)
	}
	if err := st.SeedGroupCategories(); err != nil {
		t.Fatalf("reseed: %v", err)
	}
	if g, _ := st.AllGroups(); g[0].Category == "" {
		t.Fatal("reseed wiped category")
	}
}

// 删除分类时成员分组回到未分类。
func TestDeleteGroupCategoryResetsGroups(t *testing.T) {
	st := openTemp(t)
	addGroup(t, st, "⚡ Grok Ultra")
	reseed(t, st)
	groups, err := st.AllGroups()
	if err != nil {
		t.Fatalf("groups: %v", err)
	}
	if groups[0].Category != "grok" {
		t.Fatalf("category = %q, want grok", groups[0].Category)
	}
	if err := st.DeleteGroupCategory("grok"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	groups, err = st.AllGroups()
	if err != nil {
		t.Fatalf("groups: %v", err)
	}
	if groups[0].Category != "" {
		t.Fatalf("category = %q, want empty", groups[0].Category)
	}
	cats, _ := st.AllGroupCategories()
	for _, c := range cats {
		if c.Name == "grok" {
			t.Fatal("category still present")
		}
	}
}

// 保存分组时 name 不存在要返回 ErrNoRows，避免前端误以为成功。
func TestSaveUnknownGroup(t *testing.T) {
	st := openTemp(t)
	err := st.SaveGroup(Group{Name: "不存在", DisplayName: "x", Ratio: 1, Listable: true})
	if err == nil {
		t.Fatal("expect error for unknown group")
	}
}

func TestCreateGroupPersistsAllFields(t *testing.T) {
	st := openTemp(t)
	// 建一个分类，确认新建分组能直接带分类、倍率、RPM 与可见性。
	if err := st.SaveGroupCategory(GroupCategory{Name: "claude", DisplayName: "Claude"}); err != nil {
		t.Fatalf("save category: %v", err)
	}
	want := Group{
		Name:        "Claude Opus 5.5",
		DisplayName: "Claude Opus 5.5 · 0.5倍",
		Ratio:       0.5,
		Listable:    false,
		Category:    "claude",
		RPMLimit:    12,
	}
	if err := st.CreateGroup(want); err != nil {
		t.Fatalf("create: %v", err)
	}
	groups, err := st.AllGroups()
	if err != nil {
		t.Fatalf("all groups: %v", err)
	}
	if len(groups) != 1 || groups[0] != want {
		t.Fatalf("groups = %+v, want %+v", groups, want)
	}
	if err := st.CreateGroup(want); err == nil {
		t.Fatal("duplicate create should fail")
	}
}

// 迁库顺序造成的「先播种分类、后导入分组」要能补一次归类；
// 但只要有一个分组被分过类，就不再动后面的（尊重管理端把分组留成未分类）。
func TestClassifyUnassignedOnce(t *testing.T) {
	st := openTemp(t)
	addGroup(t, st, "🧡 Claude Max")
	addGroup(t, st, "🖼 GPT Image")
	if err := st.classifyUnassignedOnce(); err != nil {
		t.Fatalf("classify: %v", err)
	}
	got := map[string]string{}
	groups, _ := st.AllGroups()
	for _, g := range groups {
		got[g.Name] = g.Category
	}
	if got["🧡 Claude Max"] != "claude" || got["🖼 GPT Image"] != "image" {
		t.Fatalf("classified = %v", got)
	}
	// 手工留空一个分组，再次调用不应被改回去
	if _, err := st.WDB().Exec(`update groups set category='' where name='🧡 Claude Max'`); err != nil {
		t.Fatalf("clear: %v", err)
	}
	if err := st.classifyUnassignedOnce(); err != nil {
		t.Fatalf("classify again: %v", err)
	}
	groups, _ = st.AllGroups()
	for _, g := range groups {
		if g.Name == "🧡 Claude Max" && g.Category != "" {
			t.Fatalf("expected untouched, got %q", g.Category)
		}
	}
}

// 分组 RPM 上限要能存进去、读出来；0 表示不限制。
func TestSaveGroupRPMLimit(t *testing.T) {
	st := openTemp(t)
	addGroup(t, st, "RPM组")
	if err := st.SaveGroup(Group{Name: "RPM组", DisplayName: "RPM组", Ratio: 1, Listable: true, RPMLimit: 18}); err != nil {
		t.Fatalf("save: %v", err)
	}
	groups, err := st.AllGroups()
	if err != nil {
		t.Fatalf("groups: %v", err)
	}
	for _, g := range groups {
		if g.Name == "RPM组" {
			if g.RPMLimit != 18 {
				t.Fatalf("rpm_limit = %d, want 18", g.RPMLimit)
			}
			return
		}
	}
	t.Fatal("group not found")
}
