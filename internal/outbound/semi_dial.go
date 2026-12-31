// semi_dial.go —— 半可信档拨号守卫：零值 netguard.Allow{} 地址族严检 +
// 一次解析只拨已验证 IP（#319）。白名单只豁免名字层，不得复用 trustedDial。

package outbound

import (
	"context"
	"fmt"
	"net"
	"net/netip"

	"github.com/oagentkit/guardx/netguard"

	"github.com/yi-nology/argus/internal/tenant"
)

func semiTrustedDial(ctx context.Context, network, addr string, s *settings,
	next func(context.Context, string, string) (net.Conn, error)) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("拨号地址非法（<invalid-addr>）")
	}
	host = normalizeHost(host)
	// 名字层豁免：全局白名单 ∪ 请求 ctx 租户的附加白名单（入口/拨号同源）。
	_, globallyAllowed := s.allow[host]
	if globallyAllowed || tenantHostAllowed(tenant.FromContext(ctx), host) {
		// 白名单只豁免名字层：地址族仍按零值 Allow 严检，不得复用会放行私网的
		// 可信档拨号（trustedDial）。
		return dialGuarded(ctx, network, addr, next, checkSemiTrustedIP)
	}
	// IP 字面量：直接按零值 Allow 判地址族后拨已验证 IP。
	if ip, parseErr := netip.ParseAddr(host); parseErr == nil {
		ip = ip.Unmap()
		if err := checkSemiTrustedIP(ip, "拨号目标"); err != nil {
			return nil, err
		}
		return dialAndVerify(ctx, network, net.JoinHostPort(ip.String(), port), ip, next)
	}
	// 一次解析、校验全部解析结果、只拨已验证的 IP：闭合「校验 → 建连」的
	// DNS rebinding 窗口。名字层与地址族统一走 kernel netguard 零值 Allow，
	// 且用已解析结果注入 resolver，不产生第二次 DNS 解析。
	ips, err := resolveTrustedHost(ctx, host)
	if err != nil {
		return nil, err
	}
	if err := netguard.CheckURLWithResolver(ctx, "http://"+host+"/", netguard.Allow{}, staticIPResolver(ips)); err != nil {
		return nil, fmt.Errorf("半可信出站目标 %q 被拒绝: %w", host, err)
	}
	return raceDial(ctx, network, port, ips, next)
}

// staticIPResolver 把已解析的 IP 集包成 netguard.URLResolver（名字层校验用，
// 避免在名字层与地址族层之间二次解析导致 rebinding）。
type staticIPResolver []netip.Addr

func (r staticIPResolver) LookupIP(context.Context, string, string) ([]net.IP, error) {
	out := make([]net.IP, 0, len(r))
	for _, ip := range r {
		out = append(out, net.IP(ip.AsSlice()))
	}
	return out, nil
}

// checkSemiTrustedIP 半可信地址族判据单源：零值 netguard.Allow{}（私网/回环/
// 链路本地/元数据/unspecified 全拒）。白名单不得放行任何受限地址族。
func checkSemiTrustedIP(ip netip.Addr, where string) error {
	if err := netguard.CheckURLWith(ipLiteralURL(ip), netguard.Allow{}); err != nil {
		return fmt.Errorf("%s %s 被半可信出站守卫拒绝: %w", where, ip, err)
	}
	return nil
}
