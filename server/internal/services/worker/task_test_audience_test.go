package worker

import "testing"

func TestTaskAudienceFilterAllows(t *testing.T) {
	cohortOf := map[string]string{"qa1": "qa-core", "qa2": "qa-core", "lone": "", "other": "qa-other"}
	test := taskAudienceFromDirectory("QA1", cohortOf)
	if test.Mode != taskAudienceModeTest || len(test.Users) != 2 {
		t.Fatalf("测试查看者应只认同 cohort: %+v", test)
	}
	lone := taskAudienceFromDirectory("lone", cohortOf)
	if lone.Mode != taskAudienceModeTest || len(lone.Users) != 1 || lone.Users[0] != "lone" {
		t.Fatalf("没有 cohort 的测试账号只认自己: %+v", lone)
	}
	employee := taskAudienceFromDirectory("boss", cohortOf)
	if employee.Mode != taskAudienceModeEmployee || len(employee.Users) != 4 {
		t.Fatalf("真实员工的集合应是全部测试账号: %+v", employee)
	}
	cases := []struct {
		name         string
		people       []string
		test, employ bool
	}{
		{"纯测试", []string{"qa1", "QA2 "}, true, false},
		{"混合", []string{"qa1", "alice"}, false, true},
		{"真实", []string{"alice", ""}, false, true},
		{"别组测试", []string{"other"}, false, false},
		{"无主", []string{"", " "}, false, true},
	}
	for _, c := range cases {
		if got := test.allows(c.people); got != c.test {
			t.Errorf("%s: 测试查看者 = %v,期望 %v", c.name, got, c.test)
		}
		if got := employee.allows(c.people); got != c.employ {
			t.Errorf("%s: 真实员工 = %v,期望 %v", c.name, got, c.employ)
		}
		if !(taskAudienceFilter{}).allows(c.people) {
			t.Errorf("%s: 零值不应过滤", c.name)
		}
	}
	if got := employee.filterUsernames([]string{"alice", "qa1", "other"}); len(got) != 1 || got[0] != "alice" {
		t.Errorf("真实员工的名单范围应剔除测试账号: %v", got)
	}
	if got := test.filterUsernames([]string{"alice", "qa1", "other"}); len(got) != 1 || got[0] != "qa1" {
		t.Errorf("测试查看者的名单范围应只剩同 cohort: %v", got)
	}
}

func TestTaskResultCacheKeySeparatesAudience(t *testing.T) {
	base := taskPageFilter{Limit: 50, VisibleUsernames: []string{"qa1"}}
	asTest, asEmployee := base, base
	asTest.Audience = taskAudienceFilter{Mode: taskAudienceModeTest, Users: []string{"qa1"}}
	asEmployee.Audience = taskAudienceFilter{Mode: taskAudienceModeEmployee, Users: []string{"qa1"}}
	keys := map[[32]byte]string{}
	for name, filter := range map[string]taskPageFilter{"none": base, "test": asTest, "employee": asEmployee} {
		pageKey, ok := taskPageCacheKey(filter)
		statsKey, ok2 := taskStatsCacheKey(taskStatsFilter{Page: filter})
		if !ok || !ok2 {
			t.Fatal("cache key failed")
		}
		for _, key := range [][32]byte{pageKey, statsKey} {
			if prev, dup := keys[key]; dup {
				t.Fatalf("缓存键冲突: %s 与 %s", prev, name)
			}
			keys[key] = name
		}
	}
	if legacyTaskListCacheKey("qa1", false, taskAudienceModeTest, "") == legacyTaskListCacheKey("qa1", false, taskAudienceModeEmployee, "") {
		t.Fatal("老列表缓存键应区分查看者类别")
	}
}
