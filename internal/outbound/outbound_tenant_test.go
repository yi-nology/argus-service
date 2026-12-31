package outbound

import "testing"

// TestCheckSemiTrustedForTenant 租户附加白名单（#96）：命中豁免名字层（地址族
// 复核仍生效——公网字面量过、链路本地不放行），未命中回落全局策略。
// 全部用 IP 字面量：resolveHost 对字面量零 DNS（沙箱无网防挂）。
func TestRegisterTenantAllowEmptyTID(t *testing.T) {
	RegisterTenantAllow("", []string{"8.8.8.8"}) // 空 tid 早退不 panic
}

func TestCheckSemiTrustedForTenant(t *testing.T) {
	Configure(ModeEnforce, nil, nil)
	t.Cleanup(func() { Configure(ModeWarn, nil, nil) })
	const public = "93.184.216.34" // 公网字面量（示例段，仅形态用）
	RegisterTenantAllow("tenant-a", []string{public})
	// 租户附加白名单内的公网地址放行（名字层豁免 + 地址族复核通过）。
	if err := CheckSemiTrustedFor("tenant-a", "https://"+public+"/x"); err != nil {
		t.Fatalf("租户白名单内地址应放行: %v", err)
	}
	// 租户白名单不放行链路本地（地址族复核仍生效）。
	if err := CheckSemiTrustedFor("tenant-a", "http://169.254.169.254/latest"); err == nil {
		t.Fatal("租户白名单不放行元数据地址")
	}
	// 私网地址在各租户/全局下均拒绝（不泄漏放行语义）。
	if err := CheckSemiTrustedFor("tenant-b", "http://169.254.169.254/"); err == nil {
		t.Fatal("tenant-b 的元数据访问应拒绝")
	}
	if err := CheckSemiTrustedFor("", "http://169.254.169.254/"); err == nil {
		t.Fatal("全局 enforce 应拒绝元数据地址")
	}
	// 重复注册覆盖（后写生效）。
	RegisterTenantAllow("tenant-a", []string{"8.8.8.8"})
	if err := CheckSemiTrustedFor("tenant-a", "https://8.8.8.8/"); err != nil {
		t.Fatalf("覆盖后新白名单应生效: %v", err)
	}
}

// TestCheckSemiTrustedForTenantWarnLogsAddressViolation warn 模式也不能静默放行：
// 租户白名单 host 解析到私网/回环时仍要做地址族复核并留告警（与 enforce 同判据），
// 只是不拦截。
func TestCheckSemiTrustedForTenantWarnLogsAddressViolation(t *testing.T) {
	log := newRecordLogger()
	Configure(ModeWarn, nil, log)
	t.Cleanup(func() { Configure(ModeWarn, nil, nil) })
	RegisterTenantAllow("tenant-warn", []string{"127.0.0.1"})
	if err := CheckSemiTrustedFor("tenant-warn", "http://127.0.0.1/x"); err != nil {
		t.Fatalf("warn 模式应告警后放行: %v", err)
	}
	found := false
	for _, w := range log.warns {
		if w == "argus.outbound.denied" {
			found = true
		}
	}
	if !found {
		t.Fatalf("warn 模式应记录 argus.outbound.denied 告警: %v", log.warns)
	}
}

// TestCheckSemiTrustedForTenantEnforceRejectsAllowlistedPrivateHost enforce 下
// 租户白名单 host 解析到回环/私网仍拒绝（白名单只豁免名字层）。
func TestCheckSemiTrustedForTenantEnforceRejectsAllowlistedPrivateHost(t *testing.T) {
	Configure(ModeEnforce, nil, nil)
	t.Cleanup(func() { Configure(ModeWarn, nil, nil) })
	RegisterTenantAllow("tenant-priv", []string{"127.0.0.1"})
	if err := CheckSemiTrustedFor("tenant-priv", "http://127.0.0.1/x"); err == nil {
		t.Fatal("enforce 下租户白名单 host 解析到回环应拒绝")
	}
}

// TestCheckSemiTrustedForTenantWarnNilLogger warn + nil logger 下地址族告警
// 不可 panic（无 logger 时静默放行）。
func TestCheckSemiTrustedForTenantWarnNilLogger(t *testing.T) {
	Configure(ModeWarn, nil, nil)
	t.Cleanup(func() { Configure(ModeWarn, nil, nil) })
	RegisterTenantAllow("tenant-nil", []string{"127.0.0.1"})
	if err := CheckSemiTrustedFor("tenant-nil", "http://127.0.0.1/x"); err != nil {
		t.Fatalf("warn+nil logger 应放行: %v", err)
	}
}

// TestTenantHostAllowed 租户附加白名单判定边界（空租户/空 host/未登记租户/未命中）。
func TestTenantHostAllowed(t *testing.T) {
	RegisterTenantAllow("t-allow-test", []string{"foo.internal"})
	t.Cleanup(func() { RegisterTenantAllow("t-allow-test", nil) })
	if !tenantHostAllowed("t-allow-test", "foo.internal") {
		t.Fatal("登记租户应命中白名单")
	}
	if tenantHostAllowed("t-allow-test", "bar.internal") {
		t.Fatal("未登记 host 不应命中")
	}
	if tenantHostAllowed("", "foo.internal") || tenantHostAllowed("t-allow-test", "") {
		t.Fatal("空租户/空 host 应返回 false")
	}
	if tenantHostAllowed("unknown-tenant", "foo.internal") {
		t.Fatal("未登记租户应返回 false")
	}
}
