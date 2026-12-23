// Package admin 提供企业现场应急运维子命令（如 argus admin reset-password）。
// 解决首管忘记密码只能手工改库的运维痛点：校验密码强度（或自动生成 16 位强密码）、
// 按 PBKDF2-HMAC-SHA256 写入并自动吊销该账号全部历史活跃会话。
package admin

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/storage"
)

// Run 子命令入口（argus admin <subcommand> [flags]）。
func Run(args []string) int {
	return runWith(args, os.Stdout, os.Stderr)
}

func runBindSSO(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("admin bind-sso", flag.ContinueOnError)
	fs.SetOutput(stderr)
	username := fs.String("user", "", "要绑定 SSO 身份的本地用户名")
	issuer := fs.String("issuer", "", "OIDC issuer（与 ARGUS_SSO_ISSUER_URL 一致，无尾斜杠）")
	subject := fs.String("subject", "", "OIDC sub（ID Token / UserInfo 的 sub）")
	dsnFlag := fs.String("dsn", "", "数据库 DSN（留空读 ARGUS_DB_DSN）")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	user := strings.TrimSpace(*username)
	iss := strings.TrimRight(strings.TrimSpace(*issuer), "/")
	sub := strings.TrimSpace(*subject)
	if user == "" || iss == "" || sub == "" {
		fmt.Fprintln(stderr, "bind-sso 需要 --user、--issuer、--subject")
		return 2
	}
	config.LoadDotEnv()
	cfg := config.Load()
	dsn := strings.TrimSpace(*dsnFlag)
	if dsn == "" {
		dsn = cfg.DBDSN
	}
	st, err := storage.Open(dsn)
	if err != nil {
		fmt.Fprintf(stderr, "打开数据库失败: %v\n", err)
		return 1
	}
	defer func() { _ = st.Close() }()
	ctx := context.Background()
	u, err := st.Auths().GetUserByUsername(ctx, user)
	if err != nil {
		fmt.Fprintf(stderr, "未找到用户 %q: %v\n", user, err)
		return 1
	}
	if u.SSOIssuer == iss && u.SSOSubject == sub {
		fmt.Fprintf(stdout, "用户 %q 已绑定该 SSO 身份。\n", u.Username)
		return 0
	}
	if u.SSOIssuer != "" || u.SSOSubject != "" {
		fmt.Fprintf(stderr, "用户 %q 已绑定其他 SSO 身份，拒绝覆盖。\n", u.Username)
		return 1
	}
	if u2, gerr := st.Auths().GetUserBySSOSubject(ctx, iss, sub); gerr == nil && u2 != nil {
		fmt.Fprintf(stderr, "该 SSO 身份已绑定用户 %q，拒绝重复绑定。\n", u2.Username)
		return 1
	}
	bound, err := st.Auths().BindSSOSubject(ctx, u.ID, iss, sub)
	if err != nil {
		fmt.Fprintf(stderr, "绑定 SSO 身份失败: %v\n", err)
		return 1
	}
	if !bound {
		fmt.Fprintf(stderr, "用户 %q 绑定状态已变化，请重试。\n", u.Username)
		return 1
	}
	fmt.Fprintf(stdout, "已绑定用户 %q 到 SSO 身份 (%s, %s)。\n", u.Username, iss, sub)
	return 0
}

func runWith(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprintln(stdout, "用法: argus admin reset-password --user <username> [--password <new-password>] [--dsn <db-dsn>]")
		fmt.Fprintln(stdout, "      argus admin bind-sso --user <username> --issuer <issuer> --subject <subject> [--dsn <db-dsn>]")
		return 0
	}
	if args[0] == "bind-sso" {
		return runBindSSO(args[1:], stdout, stderr)
	}
	if args[0] != "reset-password" {
		fmt.Fprintf(stderr, "argus admin: 未知子命令 %q（仅支持 reset-password / bind-sso）\n", args[0])
		return 2
	}
	fs := flag.NewFlagSet("admin reset-password", flag.ContinueOnError)
	fs.SetOutput(stderr)
	username := fs.String("user", "admin", "要重置密码的用户名")
	password := fs.String("password", "", "新密码（留空则自动生成 16 位高强度随机密码）")
	dsnFlag := fs.String("dsn", "", "数据库 DSN（留空读 ARGUS_DB_DSN）")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	config.LoadDotEnv()
	cfg := config.Load()
	dsn := strings.TrimSpace(*dsnFlag)
	if dsn == "" {
		dsn = cfg.DBDSN
	}
	st, err := storage.Open(dsn)
	if err != nil {
		fmt.Fprintf(stderr, "打开数据库失败: %v\n", err)
		return 1
	}
	defer func() { _ = st.Close() }()

	ctx := context.Background()
	u, err := st.Auths().GetUserByUsername(ctx, *username)
	if err != nil {
		fmt.Fprintf(stderr, "未找到用户 %q: %v\n", *username, err)
		return 1
	}
	newPwd := *password
	generated := false
	if newPwd == "" {
		newPwd, err = storage.GenerateStrongPassword()
		if err != nil {
			fmt.Fprintf(stderr, "生成随机密码失败: %v\n", err)
			return 1
		}
		generated = true
	}
	if err := st.Auths().UpdateUserPassword(ctx, u.ID, newPwd, ""); err != nil {
		fmt.Fprintf(stderr, "重置密码失败: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "已重置用户 %q 的密码（并强制吊销其全部历史活跃会话）。\n", u.Username)
	if generated {
		fmt.Fprintf(stdout, "临时密码（仅显示一次）: %s\n", newPwd)
	}
	return 0
}
