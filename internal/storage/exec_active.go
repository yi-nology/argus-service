// exec_active.go —— 本进程执行体活跃登记（#366 同进程重领避让）。
//
// 主动接管把运行中任务置回 pending 后，本进程可能仍有该任务的旧执行体未退场；
// 若同进程 worker 立即重领，会出现进程内同一任务两个执行体并存（旧执行体阻塞
// 在 LLM 调用时白烧重叠窗口，退出瞬间还可能扰乱续期）。这里按 taskID 引用
// 计数登记本进程在跑的执行体，ClaimNextPending 排除这些 ID——同进程认领延后
// 到旧执行体退场，任务仍可被其它副本立即领取。纯进程内状态，不落库、不跨副本。
package storage

// BeginTaskExecution 登记本进程一个任务执行体开始执行（引用计数 +1）。
// 与 EndTaskExecution 成对：Runner.Execute 入口登记、defer 释放。
func (s *Store) BeginTaskExecution(taskID string) { beginTaskExecution(s, taskID) }

// EndTaskExecution 登记本进程一个任务执行体退场（引用计数 -1，减到 0 移除）。
func (s *Store) EndTaskExecution(taskID string) { endTaskExecution(s, taskID) }

func beginTaskExecution(s *Store, taskID string) {
	if s == nil || taskID == "" {
		return
	}
	s.execActiveMu.Lock()
	if s.execActive == nil {
		s.execActive = make(map[string]int)
	}
	s.execActive[taskID]++
	s.execActiveMu.Unlock()
}

func endTaskExecution(s *Store, taskID string) {
	if s == nil || taskID == "" {
		return
	}
	s.execActiveMu.Lock()
	if n := s.execActive[taskID]; n > 1 {
		s.execActive[taskID] = n - 1
	} else {
		delete(s.execActive, taskID)
	}
	s.execActiveMu.Unlock()
}

// activeExecTaskIDs 本进程仍在执行的任务 ID 快照（无则 nil）。
func (s *Store) activeExecTaskIDs() []string {
	if s == nil {
		return nil
	}
	s.execActiveMu.Lock()
	defer s.execActiveMu.Unlock()
	if len(s.execActive) == 0 {
		return nil
	}
	ids := make([]string, 0, len(s.execActive))
	for id := range s.execActive {
		ids = append(ids, id)
	}
	return ids
}
