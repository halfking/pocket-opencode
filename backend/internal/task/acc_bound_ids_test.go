package task

// acc_bound_ids_test.go — ListBoundACCTaskIDs 的 PG 集成测试。
//
// ★ 2026-12-05：tasksync 镜像跳过「pocket 已委托」的 ACC 任务，判据就是
// 这张集合。它必须覆盖三个事实（缺一就是判据错了）：
//   ① SetACCBinding 写进去的 acc_task_id 一定要出现在集合里；
//   ② 行到达终态（completed/failed/cancelled）后集合**仍然**含它 ——
//     镜像跳过与状态回填是两个独立关注点，终态行不再被轮询，但它的
//     ACC uuid 依旧不该被镜像成第二行；
//   ③ 没绑定 acc_task_id 的行、以及空串绑定（SetACCBinding 的 NULLIF
//     语义），不能混进集合。
// 无 POCKET_TEST_POSTGRES_DSN 时跳过，与其余 task 集成测试同口径。

import (
	"context"
	"testing"
)

func TestListBoundACCTaskIDs(t *testing.T) {
	s, cleanup := newTestStore(t)
	defer cleanup()

	ctx := context.Background()
	// 空库 ⇒ 空集合（不报错、不 nil）
	ids, err := s.ListBoundACCTaskIDs(ctx)
	if err != nil {
		t.Fatalf("empty store: %v", err)
	}
	if len(ids) != 0 {
		t.Fatalf("empty store returned %d ids, want 0", len(ids))
	}

	// 建三行：一条带绑定（活动态）、一条带绑定（终态）、一条不带绑定
	for _, tc := range []struct{ id, status string }{
		{"t-bound-active", "active"},
		{"t-bound-done", "completed"},
		{"t-unbound", "active"},
	} {
		if err := s.CreateTask(ctx, &Task{
			ID:          tc.id,
			WorkspaceID: "ws-bound",
			Title:       tc.id,
			Status:      tc.status,
			Priority:    "normal",
		}); err != nil {
			t.Fatalf("create %s: %v", tc.id, err)
		}
	}
	if err := s.SetACCBinding(ctx, "ws-bound", "t-bound-active", Binding{
		TaskID:     "acc-uuid-active",
		DispatchID: "dispatch_a",
	}); err != nil {
		t.Fatalf("bind active: %v", err)
	}
	if err := s.SetACCBinding(ctx, "ws-bound", "t-bound-done", Binding{
		TaskID:     "acc-uuid-done",
		DispatchID: "dispatch_b",
	}); err != nil {
		t.Fatalf("bind done: %v", err)
	}

	ids, err = s.ListBoundACCTaskIDs(ctx)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	for _, want := range []string{"acc-uuid-active", "acc-uuid-done"} {
		if _, ok := ids[want]; !ok {
			t.Errorf("bound id %q missing from set (终态行也必须在集合里：镜像跳过与状态回填是两件事)", want)
		}
	}
	if _, ok := ids["t-unbound"]; ok {
		t.Errorf("本地任务 id 不该出现在绑定集合里（集合的键是 acc_task_id）")
	}
	if _, ok := ids[""]; ok {
		t.Errorf("空串不该出现在集合里")
	}
	if len(ids) != 2 {
		t.Errorf("set size = %d, want 2: %v", len(ids), ids)
	}
}
