// email_dial.go — 邮件出网拨号的统一入口（IMAP/POP3 共用）。
//
// 为什么要有这个文件（2026-12-06 生产 211 实证）：211 的出口 IP 被腾讯系
// （exmail/QQ）IMAP 风控——TCP 可连但 TLS 握手挂死（50s i/o timeout），
// 而同一台机器对 163 正常。服务端解决路径 = 给邮件出网配一个干净出口，
// 所以把三处 dial（IMAP 1 处、POP3 2 处）收敛到这里，读
// POCKET_EMAIL_PROXY（socks5://[user:pass@]host:port），空 = 直连，行为与
// 旧版一致。
//
// 只管邮件出网：其它模块（LLM 网关/Casdoor/MCP）不受这个变量影响——
// 风控是「邮箱服务商 → 出口 IP」维度的问题，不该牵连全进程出网。
package email

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"time"

	"golang.org/x/net/proxy"
)

const envEmailProxy = "POCKET_EMAIL_PROXY"

// emailDial 按配置拨号：配置了 socks5 代理就经代理连 host:port，否则直连。
// timeout 语义与 net.Dialer.Timeout 一致（只管建连）。
func emailDial(addr string, timeout time.Duration) (net.Conn, error) {
	raw := strings.TrimSpace(os.Getenv(envEmailProxy))
	if raw == "" {
		d := net.Dialer{Timeout: timeout}
		return d.Dial("tcp", addr)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid %s: %w", envEmailProxy, err)
	}
	switch u.Scheme {
	case "socks5", "socks5h":
		var auth *proxy.Auth
		if u.User != nil {
			pwd, _ := u.User.Password()
			auth = &proxy.Auth{User: u.User.Username(), Password: pwd}
		}
		d, err := proxy.SOCKS5("tcp", u.Host, auth, &net.Dialer{Timeout: timeout})
		if err != nil {
			return nil, fmt.Errorf("socks5 dialer: %w", err)
		}
		if cd, ok := d.(proxy.ContextDialer); ok {
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			return cd.DialContext(ctx, "tcp", addr)
		}
		return d.Dial("tcp", addr)
	case "direct":
		d := net.Dialer{Timeout: timeout}
		return d.Dial("tcp", addr)
	default:
		return nil, fmt.Errorf("unsupported %s scheme %q (only socks5/direct)", envEmailProxy, u.Scheme)
	}
}
