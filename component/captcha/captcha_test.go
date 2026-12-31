package captcha

import (
	"errors"
	"fmt"
	"math"
	"testing"
	"time"
)

// humanTrajectory 生成一条拟人拖拽轨迹（加速-高速-减速剖面），末点精确落在 answerX
//
// 参数：
//   - answerX: 最终拖拽偏移量
//
// 返回值：
//   - []TrajectoryPoint: 轨迹采样点
func humanTrajectory(answerX int) []TrajectoryPoint {
	times := []int64{0, 80, 170, 240, 310, 380, 470, 600}
	// 速度剖面：起步慢 → 中段快 → 收尾减速，峰值段速度约为平均速度 2 倍以上
	fracs := []float64{0.01, 0.03, 0.08, 0.18, 0.40, 0.70, 0.90, 1.0}

	traj := make([]TrajectoryPoint, len(times))
	for i, t := range times {
		traj[i] = TrajectoryPoint{
			T: t,
			X: int(math.Round(float64(answerX) * fracs[i])),
			Y: i * 2,
		}
	}
	return traj
}

// rewindIssued 将验证码的签发时间回拨，绕过「取图→校验最小间隔」时间熵校验
// （仅测试使用，模拟真实用户从取图到拖拽完成所消耗的时间）
//
// 参数：
//   - m: 管理器
//   - id: 验证码 ID
func rewindIssued(m *Manager, id string) {
	s := m.store.(*memoryStore)
	s.mu.Lock()
	entry := s.captchas[id]
	entry.IssuedAt = time.Now().Add(-time.Minute)
	s.captchas[id] = entry
	s.mu.Unlock()
}

// newTestManager 创建测试用管理器并注册清理钩子（关闭后台协程，避免协程泄漏）
//
// 参数：
//   - t: 测试对象
//
// 返回值：
//   - *Manager: 管理器
func newTestManager(t *testing.T) *Manager {
	t.Helper()
	m := NewManager()
	t.Cleanup(m.Close)
	return m
}

// TestGenerateAndVerifyFlow 覆盖取图、正确偏移校验、票据一次性消费的完整正向链路
func TestGenerateAndVerifyFlow(t *testing.T) {
	m := newTestManager(t)

	ch, err := m.Generate("1.2.3.4")
	if err != nil {
		t.Fatalf("取图失败: %v", err)
	}
	if ch.ID == "" || len(ch.BackgroundImage) == 0 || len(ch.PuzzleImage) == 0 {
		t.Fatal("挑战内容不完整")
	}
	if ch.Width != bgWidth || ch.Height != bgHeight {
		t.Fatalf("底图尺寸不符: %dx%d", ch.Width, ch.Height)
	}
	if ch.PuzzleWidth != puzzleWidth || ch.PuzzleHeight != pieceSize {
		t.Fatalf("拼图块画布尺寸不符: %dx%d，应为 %dx%d", ch.PuzzleWidth, ch.PuzzleHeight, puzzleWidth, pieceSize)
	}
	if ch.AnswerX <= 0 || ch.PuzzleTop < 0 {
		t.Fatalf("答案坐标异常: answerX=%d puzzleTop=%d", ch.AnswerX, ch.PuzzleTop)
	}

	rewindIssued(m, ch.ID)
	ticket, err := m.Verify("1.2.3.4", ch.ID, ch.AnswerX, humanTrajectory(ch.AnswerX))
	if err != nil {
		t.Fatalf("正确偏移校验失败: %v", err)
	}
	if !m.ConsumeTicket("1.2.3.4", ticket) {
		t.Fatal("有效票据消费失败")
	}
	if m.ConsumeTicket("1.2.3.4", ticket) {
		t.Fatal("票据应一次性，二次消费不应成功")
	}
}

// TestVerifyMismatch 覆盖偏移超出容差与验证码二次使用场景
func TestVerifyMismatch(t *testing.T) {
	m := newTestManager(t)

	ch, _ := m.Generate("1.2.3.4")
	rewindIssued(m, ch.ID)
	if _, err := m.Verify("1.2.3.4", ch.ID, ch.AnswerX+Tolerance+1, humanTrajectory(ch.AnswerX+Tolerance+1)); !errors.Is(err, ErrMismatch) {
		t.Fatalf("超容差偏移应返回 ErrMismatch，实际: %v", err)
	}

	// 校验失败后验证码已作废，正确偏移也无法通过
	if _, err := m.Verify("1.2.3.4", ch.ID, ch.AnswerX, humanTrajectory(ch.AnswerX)); !errors.Is(err, ErrCaptchaNotFound) {
		t.Fatalf("失败后验证码应作废，实际: %v", err)
	}

	// 容差边界内应通过
	ch2, _ := m.Generate("1.2.3.4")
	rewindIssued(m, ch2.ID)
	if _, err := m.Verify("1.2.3.4", ch2.ID, ch2.AnswerX-Tolerance, humanTrajectory(ch2.AnswerX-Tolerance)); err != nil {
		t.Fatalf("容差边界内校验应通过: %v", err)
	}
}

// TestTrajectoryValidation 覆盖行为轨迹校验：点数不足、时长异常、匀速脚本、瞬时提交均应拒绝
func TestTrajectoryValidation(t *testing.T) {
	m := newTestManager(t)

	newCaptcha := func(t *testing.T) *Challenge {
		t.Helper()
		ch, err := m.Generate("1.2.3.4")
		if err != nil {
			t.Fatalf("取图失败: %v", err)
		}
		rewindIssued(m, ch.ID)
		return ch
	}

	t.Run("无轨迹直接提交", func(t *testing.T) {
		ch := newCaptcha(t)
		if _, err := m.Verify("1.2.3.4", ch.ID, ch.AnswerX, nil); !errors.Is(err, ErrMismatch) {
			t.Fatalf("无轨迹应返回 ErrMismatch，实际: %v", err)
		}
	})

	t.Run("采样点不足", func(t *testing.T) {
		ch := newCaptcha(t)
		points := humanTrajectory(ch.AnswerX)[:MinTrajectoryPoints-1]
		if _, err := m.Verify("1.2.3.4", ch.ID, ch.AnswerX, points); !errors.Is(err, ErrMismatch) {
			t.Fatalf("点数不足应返回 ErrMismatch，实际: %v", err)
		}
	})

	t.Run("匀速脚本轨迹", func(t *testing.T) {
		ch := newCaptcha(t)
		// 等间隔、等位移的匀速轨迹：峰值速度 ≈ 平均速度，应被拒绝
		steps := 10
		traj := make([]TrajectoryPoint, 0, steps+1)
		for i := 0; i <= steps; i++ {
			traj = append(traj, TrajectoryPoint{
				T: int64(i * 60),
				X: int(math.Round(float64(ch.AnswerX) * float64(i) / float64(steps))),
				Y: 0,
			})
		}
		if _, err := m.Verify("1.2.3.4", ch.ID, ch.AnswerX, traj); !errors.Is(err, ErrMismatch) {
			t.Fatalf("匀速脚本轨迹应返回 ErrMismatch，实际: %v", err)
		}
	})

	t.Run("拖拽时长过短", func(t *testing.T) {
		ch := newCaptcha(t)
		// 8 个点但总时长 100ms（< MinDragDuration）
		points := humanTrajectory(ch.AnswerX)
		for i := range points {
			points[i].T = int64(i * 14)
		}
		if _, err := m.Verify("1.2.3.4", ch.ID, ch.AnswerX, points); !errors.Is(err, ErrMismatch) {
			t.Fatalf("拖拽时长过短应返回 ErrMismatch，实际: %v", err)
		}
	})

	t.Run("末点与提交偏移不一致", func(t *testing.T) {
		ch := newCaptcha(t)
		points := humanTrajectory(ch.AnswerX + 20)
		if _, err := m.Verify("1.2.3.4", ch.ID, ch.AnswerX, points); !errors.Is(err, ErrMismatch) {
			t.Fatalf("末点与提交偏移不一致应返回 ErrMismatch，实际: %v", err)
		}
	})

	t.Run("取图后间隔小于阈值（时间熵）", func(t *testing.T) {
		// 不依赖真实时钟间隔：Windows 上 Go 的单调时钟约 0.5~15.6ms 一个 tick，
		// 真实「取图后立即提交」可能因 Since=0 被时钟容忍逻辑放行（见 TestTimeEntropyClockNotMonotonic）。
		// 改为回拨签发时间构造确定的 50ms 间隔（保留单调时钟读数，Since 恒为 50ms），
		// 小于默认 500ms 阈值应确定性判为时间熵违规
		ch, err := m.Generate("1.2.3.4")
		if err != nil {
			t.Fatalf("取图失败: %v", err)
		}
		s := m.store.(*memoryStore)
		s.mu.Lock()
		entry := s.captchas[ch.ID]
		entry.IssuedAt = entry.IssuedAt.Add(-50 * time.Millisecond)
		s.captchas[ch.ID] = entry
		s.mu.Unlock()

		if _, err := m.Verify("1.2.3.4", ch.ID, ch.AnswerX, humanTrajectory(ch.AnswerX)); !errors.Is(err, ErrMismatch) {
			t.Fatalf("间隔小于 MinVerifyInterval 应返回 ErrMismatch，实际: %v", err)
		}
	})
}

// TestTimeEntropyClockNotMonotonic 覆盖时间熵检查对单调时钟未前进的容忍：
// Windows 上 Go 的单调时钟为内核 InterruptTime（约 0.5~15.6ms 一个 tick），
// 取图与校验可能落在同一 tick 使 Since=0；虚拟机时钟回退则使 Since 为负。
// 两种情况均无法测量真实间隔，应放行而非误判为脚本行为
func TestTimeEntropyClockNotMonotonic(t *testing.T) {
	m := newTestManager(t)

	ch, err := m.Generate("1.2.3.4")
	if err != nil {
		t.Fatalf("取图失败: %v", err)
	}

	// 把签发时间拨到未来，模拟单调时钟读数倒退（time.Since 为负）
	s := m.store.(*memoryStore)
	s.mu.Lock()
	entry := s.captchas[ch.ID]
	entry.IssuedAt = time.Now().Add(time.Second)
	s.captchas[ch.ID] = entry
	s.mu.Unlock()

	if _, err := m.Verify("1.2.3.4", ch.ID, ch.AnswerX, humanTrajectory(ch.AnswerX)); err != nil {
		t.Fatalf("单调时钟未前进（Since<=0）不应判为时间熵违规: %v", err)
	}
}

// TestIPBan 覆盖失败累计触发临时封禁，封禁期间取图与校验均被拒绝
func TestIPBan(t *testing.T) {
	m := newTestManager(t)

	// 连续失败 BanFailureLimit 次（每次失败需重新取图，因为校验即消费）
	for i := 0; i < BanFailureLimit; i++ {
		ch, err := m.Generate("1.2.3.4")
		if err != nil {
			t.Fatalf("第 %d 次取图不应被拒: %v", i+1, err)
		}
		rewindIssued(m, ch.ID)
		if _, err := m.Verify("1.2.3.4", ch.ID, ch.AnswerX+Tolerance+1, humanTrajectory(ch.AnswerX+Tolerance+1)); !errors.Is(err, ErrMismatch) {
			t.Fatalf("第 %d 次校验应返回 ErrMismatch: %v", i+1, err)
		}
	}

	// 达到阈值后 IP 被封禁：取图与校验均拒绝
	if _, err := m.Generate("1.2.3.4"); !errors.Is(err, ErrIPBanned) {
		t.Fatalf("封禁期内取图应返回 ErrIPBanned，实际: %v", err)
	}
	if _, err := m.Verify("1.2.3.4", "not-exist", 100, nil); !errors.Is(err, ErrIPBanned) {
		t.Fatalf("封禁期内校验应返回 ErrIPBanned，实际: %v", err)
	}

	// 封禁解除后恢复
	m.mu.Lock()
	m.bans["1.2.3.4"] = time.Now().Add(-time.Second)
	m.mu.Unlock()
	ch, err := m.Generate("1.2.3.4")
	if err != nil {
		t.Fatalf("封禁解除后取图不应被拒: %v", err)
	}
	rewindIssued(m, ch.ID)
	if _, err := m.Verify("1.2.3.4", ch.ID, ch.AnswerX, humanTrajectory(ch.AnswerX)); err != nil {
		t.Fatalf("封禁解除后正确校验不应被拒: %v", err)
	}
}

// TestFailureResetOnSuccess 覆盖校验成功后失败计数清零
func TestFailureResetOnSuccess(t *testing.T) {
	m := newTestManager(t)

	// 失败 BanFailureLimit-1 次，差一次触发封禁
	for i := 0; i < BanFailureLimit-1; i++ {
		ch, _ := m.Generate("1.2.3.4")
		rewindIssued(m, ch.ID)
		_, _ = m.Verify("1.2.3.4", ch.ID, ch.AnswerX+Tolerance+1, humanTrajectory(ch.AnswerX+Tolerance+1))
	}

	// 成功一次后失败计数应清零
	ch, _ := m.Generate("1.2.3.4")
	rewindIssued(m, ch.ID)
	if _, err := m.Verify("1.2.3.4", ch.ID, ch.AnswerX, humanTrajectory(ch.AnswerX)); err != nil {
		t.Fatalf("成功校验不应被拒: %v", err)
	}

	// 再次失败 BanFailureLimit-1 次仍不应封禁
	for i := 0; i < BanFailureLimit-1; i++ {
		ch, err := m.Generate("1.2.3.4")
		if err != nil {
			t.Fatalf("不应被封禁: %v", err)
		}
		rewindIssued(m, ch.ID)
		if _, err := m.Verify("1.2.3.4", ch.ID, ch.AnswerX+Tolerance+1, humanTrajectory(ch.AnswerX+Tolerance+1)); !errors.Is(err, ErrMismatch) {
			t.Fatalf("第 %d 次校验应返回 ErrMismatch: %v", i+1, err)
		}
	}
}

// TestTicketIPBinding 覆盖票据与其他 IP 不匹配场景
func TestTicketIPBinding(t *testing.T) {
	m := newTestManager(t)

	ch, _ := m.Generate("1.2.3.4")
	rewindIssued(m, ch.ID)
	ticket, err := m.Verify("1.2.3.4", ch.ID, ch.AnswerX, humanTrajectory(ch.AnswerX))
	if err != nil {
		t.Fatalf("校验失败: %v", err)
	}
	if m.ConsumeTicket("5.6.7.8", ticket) {
		t.Fatal("票据与其他 IP 不应匹配")
	}
	if !m.ConsumeTicket("1.2.3.4", ticket) {
		t.Fatal("签发 IP 消费失败")
	}
}

// TestCaptchaExpired 覆盖验证码过期场景
func TestCaptchaExpired(t *testing.T) {
	m := newTestManager(t)

	ch, _ := m.Generate("1.2.3.4")
	s := m.store.(*memoryStore)
	s.mu.Lock()
	entry := s.captchas[ch.ID]
	entry.ExpireAt = time.Now().Add(-time.Second)
	s.captchas[ch.ID] = entry
	s.mu.Unlock()

	if _, err := m.Verify("1.2.3.4", ch.ID, ch.AnswerX, humanTrajectory(ch.AnswerX)); !errors.Is(err, ErrCaptchaExpired) {
		t.Fatalf("过期验证码应返回 ErrCaptchaExpired，实际: %v", err)
	}
}

// TestRateLimit 覆盖取图与校验的 IP 限频
func TestRateLimit(t *testing.T) {
	m := newTestManager(t)

	for i := 0; i < GenerateLimitPerMin; i++ {
		if _, err := m.Generate("1.2.3.4"); err != nil {
			t.Fatalf("第 %d 次取图不应限频: %v", i+1, err)
		}
	}
	if _, err := m.Generate("1.2.3.4"); !errors.Is(err, ErrTooManyRequests) {
		t.Fatal("超过取图限频阈值应返回 ErrTooManyRequests")
	}
	// 其他 IP 不受影响
	if _, err := m.Generate("5.6.7.8"); err != nil {
		t.Fatalf("其他 IP 不应受限: %v", err)
	}

	for i := 0; i < VerifyLimitPerMin; i++ {
		if _, err := m.Verify("9.9.9.9", "not-exist", 100, nil); !errors.Is(err, ErrCaptchaNotFound) {
			t.Fatalf("第 %d 次校验应返回验证码不存在: %v", i+1, err)
		}
	}
	if _, err := m.Verify("9.9.9.9", "not-exist", 100, nil); !errors.Is(err, ErrTooManyRequests) {
		t.Fatal("超过校验限频阈值应返回 ErrTooManyRequests")
	}
}

// TestStoreFull 覆盖存量上限保护
func TestStoreFull(t *testing.T) {
	s := newMemoryStore()
	for i := 0; i < MaxStoreSize; i++ {
		id, _ := randomToken()
		_ = s.SaveCaptcha(id, CaptchaEntry{AnswerX: 100, ExpireAt: time.Now().Add(time.Minute)}, time.Minute)
	}
	m := newTestManager(t)
	m.store = s
	if _, err := m.Generate("1.2.3.4"); !errors.Is(err, ErrStoreFull) {
		t.Fatalf("存量达到上限应返回 ErrStoreFull，实际: %v", err)
	}
}

// TestConsumeTicketEmpty 覆盖空票据边界
func TestConsumeTicketEmpty(t *testing.T) {
	m := newTestManager(t)
	if m.ConsumeTicket("1.2.3.4", "") {
		t.Fatal("空票据不应消费成功")
	}
}

// TestShapeMaskInvariant 覆盖形状规格蒙版的核心不变量：
// 方形主体中心列带（距左右边缘均大于最大咬合深度 r=knobRadius）必须全程不透明，
// 保证「缺口位置对齐拼图块主体」的答案计算不受随机形状影响
func TestShapeMaskInvariant(t *testing.T) {
	leftSeen, rightSeen := false, false
	for i := 0; i < 100; i++ {
		s := randomShape()
		leftSeen, rightSeen = leftSeen || s.left != nil, rightSeen || s.right != nil
		mask := buildPuzzleMask(s)
		for y := 0; y < pieceSize; y++ {
			for x := knobRadius + knobRadius + 1; x < knobRadius+pieceSize-knobRadius-1; x++ {
				if mask.AlphaAt(x, y).A != 255 {
					t.Fatalf("主体中心列带出现透明像素: shape=%+v x=%d y=%d", s, x, y)
				}
			}
		}
	}
	// 左右两侧特征都应出现过（randomShape 保证至少一侧非空）
	if !leftSeen || !rightSeen {
		t.Fatalf("100 次随机中左右特征应均有出现: leftSeen=%v rightSeen=%v", leftSeen, rightSeen)
	}
}

// TestShapeFeatureRendering 覆盖三种特征形态的凸起/凹陷像素级渲染
func TestShapeFeatureRendering(t *testing.T) {
	edgeX := knobRadius + pieceSize // 主体右边缘
	cy := pieceSize / 2

	t.Run("圆形凸起外缘不透明", func(t *testing.T) {
		mask := buildPuzzleMask(puzzleShape{right: &sideFeature{convex: true, kind: featureCircle, cy: cy, r: knobRadius}})
		if mask.AlphaAt(edgeX+knobRadius-1, cy).A != 255 {
			t.Fatal("右侧圆形凸起外缘像素应为不透明")
		}
	})

	t.Run("圆形凹陷向内咬合", func(t *testing.T) {
		mask := buildPuzzleMask(puzzleShape{right: &sideFeature{convex: false, kind: featureCircle, cy: cy, r: knobRadius}})
		if mask.AlphaAt(edgeX-knobRadius+1, cy).A != 0 {
			t.Fatal("右侧圆形凹陷咬合区像素应为透明")
		}
	})

	t.Run("方形凸齿", func(t *testing.T) {
		mask := buildPuzzleMask(puzzleShape{right: &sideFeature{convex: true, kind: featureSquare, cy: cy, r: 8}})
		if mask.AlphaAt(edgeX+8, cy).A != 255 {
			t.Fatal("方形凸齿最外缘像素应为不透明")
		}
		if mask.AlphaAt(edgeX+8, cy-9).A != 0 {
			t.Fatal("方形凸齿高度范围外像素应保持透明")
		}
	})

	t.Run("三角齿尖端", func(t *testing.T) {
		mask := buildPuzzleMask(puzzleShape{right: &sideFeature{convex: true, kind: featureTriangle, cy: cy, r: knobRadius}})
		// 尖端附近（dx=r-1, dy=0）应不透明；同列但偏离中心（dy=2 > r-dx=1）应透明
		if mask.AlphaAt(edgeX+knobRadius-1, cy).A != 255 {
			t.Fatal("三角齿尖端附近像素应为不透明")
		}
		if mask.AlphaAt(edgeX+knobRadius-1, cy+2).A != 0 {
			t.Fatal("三角齿收缩域以外的像素应保持透明")
		}
	})
}

// TestPickDecoyX 覆盖「三一致」诱饵的水平落点约束：
// 遍历全部真缺口位置，断言落点与真缺口矩形（含 padding）水平不相交、
// 完整落在底图内且避开拼图块初始覆盖区
func TestPickDecoyRect(t *testing.T) {
	covered := 0
	for gapY := gapYMin; gapY <= gapYMax; gapY++ {
		x, y, ok := pickDecoyRect(gapY)
		if !ok {
			continue // 仅两带均空才返回失败，合法 gapY 区间内不会发生
		}
		covered++

		// 与真缺口行垂直不重叠：诱饵行整体位于真缺口行上方或下方
		if y+pieceSize >= gapY && y <= gapY+pieceSize {
			t.Fatalf("诱饵行 [%d,%d] 与真缺口行 [%d,%d] 垂直重叠: gapY=%d",
				y, y+pieceSize, gapY, gapY+pieceSize, gapY)
		}

		// 完整落在底图内（留 margin）且避开拼图块初始覆盖区
		if x < decoyXMin || x+puzzleWidth > bgWidth-decoyMargin ||
			y < decoyMargin || y+pieceSize > bgHeight-decoyMargin {
			t.Fatalf("诱饵矩形 [%d,%d,%d,%d] 越界: gapY=%d", x, y, x+puzzleWidth, y+pieceSize, gapY)
		}
	}
	// 覆盖性：每个合法 gapY 均应能找到落点（上下两侧条件并集覆盖全区间）
	if covered != gapYMax-gapYMin+1 {
		t.Fatalf("诱饵落点覆盖不全: 期望 %d，实际 %d", gapYMax-gapYMin+1, covered)
	}
}

// TestDrawChallengeWithDecoy 覆盖带诱饵的完整取图链路：多次生成均成功且答案语义不变
func TestDrawChallengeWithDecoy(t *testing.T) {
	m := newTestManager(t)
	for i := 0; i < 20; i++ {
		ch, err := m.Generate(fmt.Sprintf("1.2.3.%d", i%5+1))
		if err != nil {
			t.Fatalf("第 %d 次取图失败: %v", i+1, err)
		}
		if ch.AnswerX < gapXMin-knobRadius || ch.PuzzleTop < 0 {
			t.Fatalf("第 %d 次答案坐标异常: answerX=%d puzzleTop=%d", i+1, ch.AnswerX, ch.PuzzleTop)
		}
	}
}

// TestMemoryStoreTicketSemantics 覆盖内存存储的票据消费语义：
// IP 不匹配的有效票据不销毁，可被签发 IP 消费；过期票据消费失败且被顺手清理
func TestMemoryStoreTicketSemantics(t *testing.T) {
	s := newMemoryStore()
	ticket := "test-ticket"
	if err := s.SaveTicket(ticket, TicketEntry{IP: "1.1.1.1", ExpireAt: time.Now().Add(time.Minute)}, time.Minute); err != nil {
		t.Fatalf("保存票据失败: %v", err)
	}

	// 其他 IP 消费失败，票据保留
	if ok, _ := s.TakeTicket(ticket, "2.2.2.2"); ok {
		t.Fatal("其他 IP 不应消费成功")
	}
	s.mu.Lock()
	_, exists := s.tickets[ticket]
	s.mu.Unlock()
	if !exists {
		t.Fatal("IP 不匹配的尝试不应销毁票据")
	}

	// 签发 IP 消费成功，票据删除
	if ok, _ := s.TakeTicket(ticket, "1.1.1.1"); !ok {
		t.Fatal("签发 IP 应消费成功")
	}

	// 过期票据：消费失败且被清理
	_ = s.SaveTicket("expired", TicketEntry{IP: "1.1.1.1", ExpireAt: time.Now().Add(-time.Second)}, 0)
	if ok, _ := s.TakeTicket("expired", "1.1.1.1"); ok {
		t.Fatal("过期票据不应消费成功")
	}
	s.mu.Lock()
	_, exists = s.tickets["expired"]
	s.mu.Unlock()
	if exists {
		t.Fatal("过期票据应被顺手清理")
	}
}

// TestManagerConfigOverrides 覆盖配置选项生效路径：WithConfig 零值回填默认、显式覆盖生效
func TestManagerConfigOverrides(t *testing.T) {
	// WithConfig 仅显式设置一个字段，其余字段应保持默认值
	m := NewManager(WithConfig(Config{CaptchaTTL: time.Minute}))
	t.Cleanup(m.Close)
	if m.cfg.CaptchaTTL != time.Minute {
		t.Fatalf("显式覆盖的 CaptchaTTL 未生效: %v", m.cfg.CaptchaTTL)
	}
	if m.cfg.TicketTTL != TicketTTL || m.cfg.Tolerance != Tolerance {
		t.Fatalf("未覆盖字段应保持默认值: ticketTTL=%v tolerance=%d", m.cfg.TicketTTL, m.cfg.Tolerance)
	}

	// 个别选项函数
	m2 := NewManager(WithCaptchaTTL(30*time.Second), WithTicketTTL(time.Minute), WithTolerance(5), WithRateLimit(10, 20))
	t.Cleanup(m2.Close)
	if m2.cfg.CaptchaTTL != 30*time.Second || m2.cfg.TicketTTL != time.Minute ||
		m2.cfg.Tolerance != 5 || m2.cfg.GenerateLimitPerMin != 10 || m2.cfg.VerifyLimitPerMin != 20 {
		t.Fatalf("选项函数未生效: %+v", m2.cfg)
	}
}

// TestManagerClose 覆盖 Close 幂等性：多次调用不 panic
func TestManagerClose(t *testing.T) {
	m := NewManager()
	m.Close()
	m.Close()
}
