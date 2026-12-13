// 缺省只读策略表：保守起步集——不在表=非只读；生产按需经 Table 自定义扩展
// （对标 ZCode 的表驱动形态：每命令声明安全 flag 及其值形态）。
package bashguard

import "sync"

// 缺省表预编译一次：defaultCommands 是百余行字面量 + 数十个小 map，原先
// Analyze(t==nil) 每次都整表重建，纯属热路径浪费。模板只读共享；对外
// DefaultTable 仍返回可安全改写的副本。
//
// defaultTable 只读共享模板（调用方不得改写；仅供 Analyze 缺省路径）——
// sync.OnceValue 单源惰性构造（Go 1.21 起的惯用形态，零值 Once + 手写 Do
// 的样板省掉）。
var defaultTable = sync.OnceValue(func() *Table {
	return &Table{Commands: defaultCommands(), Destructive: defaultDestructive()}
})

// DefaultTable 内置缺省策略表（副本：调用方改表不影响后续 DefaultTable）。
func DefaultTable() *Table {
	tpl := defaultTable()
	return &Table{
		Commands:    clonePolicies(tpl.Commands),
		Destructive: clonePolicies(tpl.Destructive),
	}
}

// clonePolicies 浅拷贝策略映射：外层键值独立，SafeFlags/Subcommands 内层共享
// 模板（缺省表调用方按契约只增删命令/改 ReadOnly/UnsafeFlags，不动内层 map；
// 需要内层可写时自建 Table 而不是改副本里的共享引用）。
func clonePolicies(src map[string]Policy) map[string]Policy {
	if src == nil {
		return nil
	}
	out := make(map[string]Policy, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func defaultCommands() map[string]Policy {
	ro := func(flags map[string]FlagKind, unsafe ...string) Policy {
		return Policy{ReadOnly: true, SafeFlags: flags, UnsafeFlags: unsafe}
	}
	roNoBare := func(flags map[string]FlagKind, unsafe ...string) Policy {
		return Policy{ReadOnly: true, SafeFlags: flags, UnsafeFlags: unsafe, NoBareOperands: true}
	}
	bools := func(flags ...string) map[string]FlagKind {
		m := map[string]FlagKind{}
		for _, f := range flags {
			m[f] = FlagBool
		}
		return m
	}
	with := func(flags map[string]FlagKind, kv ...string) map[string]FlagKind {
		for i := 0; i+1 < len(kv); i += 2 {
			flags[kv[i]] = FlagKind(kv[i+1])
		}
		return flags
	}

	commands := map[string]Policy{
		// ---- 查看类 ----
		"cat":     ro(bools("-n", "-b", "-E", "-T", "-s", "-A", "-v", "-u", "-e")),
		"ls":      ro(bools("-l", "-a", "-la", "-lah", "-lh", "-1", "-R", "-d", "-F", "-h", "-i", "-r", "-S", "-t", "-Z", "-p", "-A")),
		"head":    ro(with(bools("-q", "-v"), "-n", "string", "-c", "string")),
		"tail":    ro(with(bools("-q", "-v", "-f"), "-n", "string", "-c", "string")),
		"wc":      ro(bools("-l", "-w", "-c", "-m", "-L")),
		"grep":    ro(with(bools("-i", "-v", "-n", "-r", "-R", "-E", "-F", "-w", "-x", "-c", "-l", "-L", "-h", "-H", "-q", "-s", "-o", "-a", "-b", "-P", "-Z", "-m", "-A", "-B", "-C", "-G"), "-e", "string", "-f", "string", "--color", "optional", "--include", "string", "--exclude", "string", "--exclude-dir", "string")),
		"egrep":   ro(bools("-i", "-v", "-n", "-r", "-c", "-l", "-q", "-s", "-o", "-a"), "-e", "string"),
		"fgrep":   ro(bools("-i", "-v", "-n", "-r", "-c", "-l", "-q", "-s", "-o", "-a")),
		"diff":    ro(with(bools("-u", "-c", "-q", "-s", "-r", "-y", "-i", "-w", "-B", "-N", "-a", "-p", "-l", "-h"), "-U", "string", "-L", "string", "-x", "string", "--color", "optional")),
		"find":    ro(with(bools("-print", "-print0", "-ls", "-H", "-L", "-P"), "-name", "string", "-iname", "string", "-path", "string", "-ipath", "string", "-regex", "string", "-type", "string", "-maxdepth", "string", "-mindepth", "string", "-size", "string", "-mtime", "string", "-atime", "string", "-ctime", "string", "-newer", "string", "-user", "string", "-group", "string", "-perm", "string"), "-delete", "-exec", "-execdir", "-ok", "-okdir", "-fprint", "-fprint0", "-fls"),
		"file":    ro(bools("-b", "-z", "-L", "-h", "-i", "-k")),
		"stat":    ro(with(bools("-f", "-L", "-c"), "-t", "string", "-s", "string", "-F", "string")),
		"du":      ro(with(bools("-h", "-s", "-a", "-c", "-k", "-m", "-x", "-H", "-L", "-S", "-t"), "-d", "string", "--max-depth", "string", "--threshold", "string")),
		"df":      ro(bools("-h", "-H", "-k", "-l", "-P", "-T", "-i", "-a", "-B", "-g", "-m")),
		"ps":      ro(with(bools("-a", "-u", "-x", "-e", "-f", "-F", "-l", "-j", "-A", "-r", "-v", "-p"), "-o", "string", "-U", "string", "-G", "string", "-s", "string")),
		"which":   ro(bools("-a", "-s", "-v")),
		"whereis": ro(with(bools("-b", "-m", "-s", "-u"), "-B", "string", "-M", "string", "-S", "string")),
		"type":    ro(bools("-a", "-t", "-P", "-p", "-f")),
		// command 是命令派发元字符：必须 Wrapper 化（剥 flag 后按内核命令判
		// 定）——此前无 Wrapper 无子命令表，`command git push` 的裸操作数被当
		// 不透明数据放行、判只读（第六轮审计 C 级）
		"command":  {Wrapper: true, SafeFlags: bools("-v", "-V", "-p")},
		"uname":    ro(with(bools("-a", "-s", "-n", "-r", "-v", "-m", "-p", "-i", "-o"), "-K", "string")),
		"id":       ro(with(bools("-u", "-g", "-G", "-n", "-r", "-Z", "-z"), "-a", "bool")),
		"whoami":   ro(bools()),
		"hostname": ro(bools("-f", "-s", "-i", "-I", "-a", "-d", "-y", "-n")),
		"pwd":      ro(bools("-L", "-P")),
		// date：-s/--set 设系统时钟=写（GNU 形态）；macOS 裸操作数设时钟
		//（031812002025）→ NoBareOperands，+FORMAT 格式串豁免；-r 消费文件名
		//（GNU date -r FILE 显示文件时间，值型）
		"date": {ReadOnly: true, NoBareOperands: true, AllowBareOperandsPrefix: []string{"+"},
			SafeFlags:   with(bools("-u", "-R", "-q", "-I", "-U"), "-d", "string", "-r", "string", "-v", "string", "-j", "string", "-f", "string"),
			UnsafeFlags: []string{"-s", "--set"}},
		"printenv":  ro(bools("-0")),
		"echo":      ro(bools("-n", "-e")),
		"printf":    ro(bools()),
		"basename":  ro(bools("-a", "-s", "-z")),
		"dirname":   ro(bools("-z")),
		"realpath":  ro(bools("-e", "-m", "-s", "-q", "-P", "-L", "-z")),
		"readlink":  ro(with(bools("-f", "-e", "-m", "-n", "-q", "-s", "-v", "-z"), "-r", "bool")),
		"md5sum":    ro(bools("-b", "-c", "--tag", "-t", "-z", "--quiet", "--strict", "--status", "--warn")),
		"sha256sum": ro(bools("-b", "-c", "--tag", "-t", "-z", "--quiet", "--strict", "--status", "--warn")),
		"sha1sum":   ro(bools("-b", "-c", "--tag", "-t", "-z", "--quiet", "--strict", "--status", "--warn")),
		"base64":    ro(bools("-d", "-D", "-e", "-i", "-n", "-u")),
		"sort":      ro(with(bools("-b", "-d", "-f", "-g", "-i", "-M", "-h", "-n", "-r", "-R", "-c", "-C", "-u", "-V", "-k", "-t", "-m", "-s", "-z", "-S"), "-T", "string", "--parallel", "string"), "-o", "-o="), // -o 输出文件=写（含折叠 -ro 形态）
		"uniq":      ro(with(bools("-c", "-d", "-D", "-u", "-i", "-s", "-z"), "-f", "string", "-w", "string")),
		"cut":       ro(with(bools("-b", "-c", "-f", "-d", "-s", "-z", "--complement"), "-n", "string", "--output-delimiter", "string")),
		"tr":        ro(bools("-c", "-C", "-d", "-s", "-t", "-u")),
		"rev":       ro(bools()),
		"column":    ro(bools("-t", "-s", "-c", "-n", "-e", "-H", "-R", "-r", "-V", "-N", "-E", "-g", "-F", "-L", "-J")),
		// sed 是含 I/O 原语的 mini-language（w/W 写文件、e/s///e 执行命令）：
		// ReadOnly 只覆盖脚本本体过受限文法（CheckArgs 深度校验脚本内容，
		// tools#81——flag 表与 NoBareOperands 看不到脚本串里的 w/W/e/r/R）；
		// -f/--file 的脚本内容静态不可证，由钩子拒。
		"sed": {ReadOnly: true, CheckArgs: sedArgsCheck,
			SafeFlags:   with(bools("-n", "-E", "-r", "-z", "-s", "--silent", "--quiet"), "-e", "string", "-f", "string", "--expression", "string", "--file", "string"),
			UnsafeFlags: []string{"-i", "--in-place", "-i.bak", "-w", "--follow-symlinks"}},
		"less": ro(bools("-N", "-R", "-F", "-X", "-S", "-i", "-n", "-E", "-q", "-Q", "-M", "-m", "-g", "-j", "-w", "-z", "-A", "-B", "-C")),
		"jq":   ro(with(bools("-r", "-c", "-n", "-e", "-s", "-S", "-a", "-C", "-M", "--tab", "-j", "-0", "-f"), "--arg", "string", "--argjson", "string", "--slurpfile", "string", "--rawfile", "string", "--raw-input", "bool", "--jsonargs", "bool"), "--raw-output0", "-o", "--output", "-o="),
		// awk/tee/rm/mv/cp/chmod 等写或不可证明命令刻意不在表（未知=非只读）
	}

	// git 子命令表（核心只读集；不在表=非只读）
	gitSubs := map[string]Policy{
		"status":    ro(with(bools("-s", "-b", "--porcelain", "--short", "--long", "-z", "-v", "--ignored", "--no-renames", "--find-renames"), "-u", "bool", "--untracked-files", "optional", "--column", "optional", "--ahead-behind", "bool")),
		"log":       ro(with(bools("--oneline", "-p", "--stat", "--shortstat", "--graph", "--decorate", "--all", "--follow", "--name-only", "--name-status", "-z", "--no-merges", "--merges", "--first-parent", "--reverse", "--color", "-i", "-g", "--raw", "--numstat", "--dirstat", "--compact-summary", "--format", "-1", "-2", "-3", "-4", "-5", "--relative-date", "--date", "--pretty", "-n"), "--since", "string", "--until", "string", "--author", "string", "--grep", "string", "-G", "string", "-S", "string", "--max-count", "string", "--skip", "string", "-L", "string", "--format=", "string", "--pretty=", "string")),
		"diff":      ro(with(bools("--stat", "--shortstat", "--cached", "--staged", "-p", "-u", "--name-only", "--name-status", "--raw", "--numstat", "-z", "--no-color", "--color", "--word-diff", "--check", "--summary", "--exit-code", "--quiet", "-M", "-C", "--find-renames", "--find-copies", "--abbrev", "--full-index", "--binary", "--patch-with-stat", "-R", "-a", "--text", "--ignore-all-space", "--ignore-space-change", "-b", "-w", "--ignore-blank-lines", "--ignore-cr-at-eol", "-U", "--unified", "--function-context", "-W"), "-U", "optional", "--unified", "optional", "--anchored", "string", "--diff-filter", "string", "-l", "string", "--inter-hunk-context", "string", "--output-indicator-new", "string")),
		"show":      ro(with(bools("--stat", "--shortstat", "-s", "--format", "--oneline", "--name-only", "--name-status", "--raw", "--numstat", "-p", "-u", "--no-patch", "--abbrev-commit", "--no-notes", "--notes", "--pretty"), "--format", "optional", "--pretty", "optional", "-S", "string", "-G", "string")),
		"blame":     ro(with(bools("-p", "--porcelain", "--line-porcelain", "-c", "-f", "-n", "-e", "-w", "-M", "-C", "--no-abbrev", "--root", "--show-stats", "--date", "-t", "-l"), "-L", "string", "--since", "string", "-S", "string", "--contents", "string", "--date=", "string")),
		"rev-parse": ro(bools("--short", "--verify", "--quiet", "-q", "--git-dir", "--show-toplevel", "--is-inside-work-tree", "--is-bare-repository", "--abbrev-ref", "--symbolic-full-name", "--show-prefix", "--show-cdup", "--absolute-git-dir", "--all", "--branches", "--tags", "--remotes", "--default", "--sq", "--revs-only", "--no-revs", "--flags", "--no-flags", "--local-env-vars")),
		"ls-files":  ro(with(bools("-c", "--cached", "-d", "--deleted", "-m", "--modified", "-o", "--others", "-i", "--ignored", "-s", "--stage", "-u", "--unmerged", "-k", "--killed", "-z", "-x", "-X", "--full-name", "--abbrev", "--debug", "-t", "-v", "-f", "--eol", "--sparse"), "--exclude", "string", "--exclude-from", "string", "--exclude-per-directory", "string", "--error-unmatch", "bool")),
		"ls-remote": ro(with(bools("--heads", "-h", "--tags", "-t", "--refs", "--quiet", "-q", "--exit-code", "--get-url", "--symref", "--sort"), "--sort", "optional", "-o", "string")),
		"describe":  ro(with(bools("--all", "--tags", "--contains", "--abbrev", "--candidates", "--exact-match", "--debug", "--long", "--match", "--always", "--first-parent", "--exclude", "--dirty", "--broken"), "--match", "string", "--exclude", "string", "--abbrev", "optional", "--candidates", "optional")),
		"shortlog":  ro(bools("-n", "-s", "-e", "-w", "--summary", "--email", "--numbered", "--committer", "--group")),
		// reflog：裸形态 = show（只读）；delete/expire 是写（tools#102：
		// git reflog delete <ref>@{n} 删引用日志条目，不可逆写）——子命令表
		// 之外一律拒。show 带与父层同款 flag（git reflog show 透传 log 选项），
		// 操作数（<ref>@{n}）是只读形态放行
		"reflog": {ReadOnly: true,
			SafeFlags: with(bools("--all", "--date", "--relative-date", "--oneline", "--no-abbrev"), "--since", "string", "--until", "string", "-n", "string", "--date=", "string"),
			Subcommands: map[string]Policy{
				"show":   ro(with(bools("--all", "--date", "--relative-date", "--oneline", "--no-abbrev"), "--since", "string", "--until", "string", "-n", "string", "--date=", "string")),
				"exists": ro(bools()),
			}},
		"remote": {ReadOnly: true,
			SafeFlags: bools("-v", "--verbose"), // git remote -v = 列表（带 URL）
			Subcommands: map[string]Policy{
				"show":    ro(with(bools("-n"), "--prune", "bool", "--all", "bool")),
				"get-url": ro(bools("--push", "--all")),
			}}, // rename/set-url 等写形态不在子表则拒
		// branch/tag：裸=列表，<名>=创建/打标（写）→ NoBareOperands；-l/--list
		// 是列表开关，其后的**模式参数**以裸操作数出现却是只读列举形态
		//（tools#104：git tag -l 'v1*' 曾被一刀拒）——登记 FlagOptional 吃掉
		// 紧随的一个操作数（git 自身拒绝「列表 + 打标」混合形态，无写路径旁路；
		// 多模式/隔旗形态保守仍拒，与既有方向一致）
		"branch": roNoBare(with(bools("-a", "--all", "-v", "-vv", "--verbose", "-r", "--remotes", "--show-current", "--no-color", "--color", "-q", "--quiet"), "--list", "optional", "--contains", "string", "--merged", "string", "--no-merged", "string", "--sort", "string", "--points-at", "string")),
		"tag":    roNoBare(with(bools(), "-l", "optional", "--list", "optional", "-n", "optional", "--sort", "optional", "--contains", "optional", "--points-at", "optional")), // 裸=列表；git tag <名> 打标=写
		"stash": {ReadOnly: true, NoBareOperands: true, Subcommands: map[string]Policy{ // 裸=push（写）；list/show 只读
			"list": ro(bools()),
			"show": ro(with(bools("-p", "--patch", "--stat", "--name-only", "--name-status", "-u"), "--format", "optional", "--pretty", "optional")),
		}},
		"config": roNoBare(with(bools("-l", "--list", "-z", "--null", "--name-only", "--show-origin", "--show-scope", "--show-scope"), "--get", "string", "--get-all", "string", "--get-regexp", "string", "--type", "optional", "--default", "string", "--get-color", "string", "--get-colorbool", "string"), "--global", "--local", "--system", "--file", "-f", "--unset", "--unset-all", "--replace-all", "--add", "--edit", "-e"), // --unset/--add/--edit 是写；--get 消费键名
		"var":    ro(bools("-l", "--list")),
		"worktree": {ReadOnly: true, NoBareOperands: true, Subcommands: map[string]Policy{
			"list": ro(with(bools("--porcelain", "-v", "--verbose", "-z"), "--expire", "string")),
		}},
		// fsck：--lost-found 把悬空对象写进 .git/lost-found/（tools#102）——
		// 移出 SafeFlags（未知即拒），其余诊断 flag 保持只读
		"fsck":          ro(bools("--full", "--no-full", "--strict", "--no-strict", "--unreachable", "--dangling", "--connectivity-only", "--no-reflogs", "-v", "--verbose", "--progress", "--no-progress")),
		"count-objects": ro(bools("-v", "--verbose", "-H", "--human-readable")),
		"cat-file":      ro(with(bools("-t", "-s", "-e", "-p", "--batch", "--batch-check", "--batch-all-sha1s", "--buffer", "-z", "--follow-symlinks", "--textconv", "--filters"), "--path", "string", "--batch-command", "bool")),
		"show-ref":      ro(bools("--head", "-d", "--dereference", "-s", "--hash", "--abbrev", "--tags", "--heads", "-q", "--verify", "--exclude-existing")),
	}
	commands["git"] = Policy{ReadOnly: true,
		// git 全局前置 flag（git -C dir status / git -c k=v log）
		SafeFlags: with(bools("--no-pager", "--no-optional-locks", "--no-replace-objects", "--literal-pathspecs"),
			"-C", "string", "-c", "string", "--git-dir", "string", "--work-tree", "string"),
		Subcommands: gitSubs}

	// 安全包装：剥壳判定内核
	wrapperFlags := func(kv ...string) Policy {
		return Policy{Wrapper: true, SafeFlags: with(map[string]FlagKind{}, kv...)}
	}
	commands["env"] = Policy{Wrapper: true, SafeFlags: with(bools("-i", "-0"), "-u", "string")} // env KEY=V cmd / env -u NAME cmd
	commands["nice"] = wrapperFlags("-n", "string")
	commands["nohup"] = Policy{Wrapper: true}
	commands["time"] = Policy{Wrapper: true, SafeFlags: bools("-p")}
	commands["stdbuf"] = wrapperFlags("-o0", "bool", "-oL", "bool", "-oM", "string", "-e0", "bool", "-eL", "bool", "-eM", "string", "-i0", "bool", "-iL", "bool", "-iM", "string")
	commands["timeout"] = Policy{Wrapper: true, ConsumeBare: 1, SafeFlags: with(bools("-k", "-s", "--preserve-status", "--foreground", "-v"), "-k", "string", "-s", "string")}
	commands["xargs"] = Policy{Wrapper: true, SafeFlags: with(bools("-r", "-0", "-d", "-t", "-p", "-E", "-n", "-P", "-L", "-l", "-I", "-J", "-S", "-s", "-x", "-a"), "-d", "string", "-E", "string", "-n", "string", "-P", "string", "-L", "string", "-I", "string", "-J", "string", "-S", "string", "-s", "string", "-a", "string")}

	return commands
}

// defaultDestructive 内置不可逆规则表（缺省档）。
//
// 这是一张**共享表**：每个带 shell 工具的宿主本来都要自己写一份「哪些命令
// 不可逆」的判定，而漏判一条的代价是命令真跑了。表驱动比各写一份可靠。
//
// 判据形态与 issue 一致：命令名决定 + flag 决定 + flag 与参数值组合决定。
// 键尾 "*" 是前缀族（mkfs 系列）。
//
// ⚠️ 语义边界：命中=不可逆；**没命中不等于安全**（只意味着没命中已知规则）。
func defaultDestructive() map[string]Policy {
	return map[string]Policy{
		// 递归删除：带递归标志才算不可逆（删单个文件不算——那还能从回收站捞回来）
		"rm": {DestructiveFlags: []string{"-r", "-R", "--recursive"}},
		// 建文件系统 / 抹盘：写设备，恒不可逆
		"mkfs*":  {Destructive: true},
		"mke2fs": {Destructive: true},
		"mkswap": {Destructive: true},
		"wipefs": {Destructive: true},
		// dd 写设备：of= 是写目标（if= 只是读源）
		"dd": {DestructiveArgs: []string{"of="}},
		// 关机 / 重启 / 换内核：恒不可逆
		"shutdown": {Destructive: true},
		"reboot":   {Destructive: true},
		"poweroff": {Destructive: true},
		"halt":     {Destructive: true},
		"kexec":    {Destructive: true},
		// systemctl：停用/屏蔽服务与关机类子命令
		"systemctl": {Subcommands: map[string]Policy{
			"disable":  {Destructive: true},
			"mask":     {Destructive: true},
			"poweroff": {Destructive: true},
			"reboot":   {Destructive: true},
			"halt":     {Destructive: true},
			"kexec":    {Destructive: true},
		}},
		// 递归改权限 / 属主：改完不知道原来是什么（不可复原）
		"chmod": {DestructiveFlags: []string{"-R", "--recursive"}},
		"chown": {DestructiveFlags: []string{"-R", "--recursive"}},
		// 强杀：杀掉的进程回不来
		"kill":    {DestructiveArgs: []string{"-9", "KILL", "SIGKILL"}},
		"killall": {DestructiveArgs: []string{"-9", "KILL", "SIGKILL"}},
		// pkill 与 killall 同族：按名强杀，进程回不来（tools#235）——登记
		// 纪律不得断一条，漏判的代价是命令真跑了。
		"pkill": {DestructiveArgs: []string{"-9", "KILL", "SIGKILL"}},
		// 「在别处执行」包装器（tools#117）：容器/命名空间/切用户/瞬态服务里
		// 跑的内核命令与裸命令同效同档——docker exec web rm -rf /data 与
		// rm -rf /data 必须同判。InnerCmd 是内层命令定位规则（形态见
		// InnerCmdLoc），判定复用 execPayloadScan/kernelScan 机制（包装不得
		// 洗白内核）；定位歪了只会让段变宽不会变窄，与 kernelScan 同一条
		// 保守纪律。docker/podman/kubectl 是子命令形态（规则登记在子项），
		// 其余直接登记在本层。
		"docker": {Subcommands: map[string]Policy{
			"exec":   {InnerCmd: []InnerCmdRule{{Loc: InnerAfterOperand}}},
			"run":    {InnerCmd: []InnerCmdRule{{Loc: InnerAfterOperand}}},
			"create": {InnerCmd: []InnerCmdRule{{Loc: InnerAfterOperand}}},
		}},
		"podman": {Subcommands: map[string]Policy{
			"exec":   {InnerCmd: []InnerCmdRule{{Loc: InnerAfterOperand}}},
			"run":    {InnerCmd: []InnerCmdRule{{Loc: InnerAfterOperand}}},
			"create": {InnerCmd: []InnerCmdRule{{Loc: InnerAfterOperand}}},
		}},
		// kubectl 删除：对象删掉就没了；exec 的载荷在 `--` 之后（tools#117：
		// 此前只登记 delete，exec 早退使内层 rm 漏出不可逆档）
		"kubectl": {Subcommands: map[string]Policy{
			"delete": {Destructive: true},
			"exec":   {InnerCmd: []InnerCmdRule{{Loc: InnerAfterDashes}}},
		}},
		// chroot NEWROOT CMD：第二个操作数起是内核（常写绝对路径 /bin/rm）
		"chroot": {InnerCmd: []InnerCmdRule{{Loc: InnerAfterOperand}}},
		// nsenter … -- CMD：进宿主命名空间，破坏面比容器更大（nsenter -t 1
		// 直达宿主根文件系统）；缺 `--` 退化取跳过旗标与一个裸操作数后的段
		"nsenter": {InnerCmd: []InnerCmdRule{{Loc: InnerAfterDashes}}},
		// su：-c/--command/--session-command 的值本身就是命令行（按 shell 文本
		// 再判一次）；登录尾段（部分 su 实现会直接 exec，如 su root rm …）保守
		// 同判
		"su": {InnerCmd: []InnerCmdRule{
			{Loc: InnerFlagValue, Flags: []string{"-c", "--command", "--session-command"}},
			{Loc: InnerAfterOperand},
		}},
		// ssh 远程执行（tools#162）：内层命令在**远端** shell 执行，与裸命令
		// 同效——`ssh host 'rm -rf /data'` 的内层以单个含空格 token 到达
		//（innerKernelVerdict 的 shell 文本兜底接住，与 #134 给 su 的机制同款），
		// 多词形态（ssh host rm -rf /data）走段内 kernelScan。此前 ssh 不在
		// 任何表里，同族的 docker exec 判 true、ssh 判 false——只差表登记。
		"ssh": {InnerCmd: []InnerCmdRule{{Loc: InnerAfterOperand}}},
		// rsync --delete：按源删目标侧多出的文件（删掉就没了，tools#162 探针
		// F4 同批形态）——与 rm 同纪律：带删除面的 flag 才算不可逆。
		"rsync": {DestructiveFlags: []string{
			"--delete", "--delete-before", "--delete-after", "--delete-excluded",
		}},
		// systemd-run：瞬态服务里跑的内核 = 首个裸操作数起的整段
		"systemd-run": {InnerCmd: []InnerCmdRule{{Loc: InnerFirstOperand}}},
		// shell 文本派发器（tools#134）：-c 的值/eval 的操作数本身就是命令行
		//（bash -c 'rm -rf /' 的 argv 是 ["-c","rm -rf /"]，kernelScan 只见
		// 整串查表不命中）——旗标值/操作数按 shell 文本走 Analyze 再判，
		// 与 su -c 同机制。五族 POSIX shell 全登记。
		"sh":   {InnerCmd: []InnerCmdRule{{Loc: InnerFlagValue, Flags: []string{"-c"}}}},
		"bash": {InnerCmd: []InnerCmdRule{{Loc: InnerFlagValue, Flags: []string{"-c"}}}},
		"zsh":  {InnerCmd: []InnerCmdRule{{Loc: InnerFlagValue, Flags: []string{"-c"}}}},
		"dash": {InnerCmd: []InnerCmdRule{{Loc: InnerFlagValue, Flags: []string{"-c"}}}},
		"ksh":  {InnerCmd: []InnerCmdRule{{Loc: InnerFlagValue, Flags: []string{"-c"}}}},
		"eval": {InnerCmd: []InnerCmdRule{{Loc: InnerOperandShellText}}},
		// 清日志：--vacuum-* 把旧日志真删掉
		"journalctl": {DestructiveFlags: []string{"--vacuum-time", "--vacuum-size", "--vacuum-files"}},
		// find 批量删除（tools#107）：-delete 是批量不可逆删除；-exec/-execdir/
		// -ok/-okdir 的载荷是一段内核命令，rm -rf 写进去与裸 rm -rf 同效——
		// ExecFlags 让判定链对段内命令再判一次（包装不得洗白内核）。-exec 段里
		// 是只读内核（grep）不受影响；-ok/-okdir 每次要交互确认、破坏性弱于
		// -exec，但同样能删文件，保守一并纳入。
		"find": {DestructiveArgs: []string{"-delete"},
			ExecFlags: []string{"-exec", "-execdir", "-ok", "-okdir"}},
		// git 家族（tools#107 同表缺口）：历史改写 / 强推 / 强制清理不可逆
		//（下游 jumpserver-kit 自维护的 destructiveGit 同判，生态共识已有）。
		// SafeFlags 登记 git 全局前置旗：splitSubcommand 按**本层白名单**消费
		// 前置旗后才能定位子命令——白名单为空时 `-C dir` 直接判「flag 不在
		// 本层安全表」退进兜底循环，兜底把 --force 丢在子命令之前，`git -C dir
		// push --force` 曾据此漏判。
		"git": {SafeFlags: map[string]FlagKind{
			"-C":                   FlagString,
			"-c":                   FlagString,
			"--git-dir":            FlagString,
			"--work-tree":          FlagString,
			"--no-pager":           FlagBool,
			"--no-optional-locks":  FlagBool,
			"--no-replace-objects": FlagBool,
			"--literal-pathspecs":  FlagBool,
		}, Subcommands: map[string]Policy{
			"reset": {DestructiveFlags: []string{"--hard"}},
			"clean": {DestructiveFlags: []string{"-f", "--force"}},
			// push（tools#174）：强推语法面不止 --force 旗——`+refspec`（plus
			// 前缀）与 --force 同效（DestructiveArgs 前缀匹配覆盖
			// "+refs/heads/main:…" 整段）；--delete 与 `:refspec`（空 src
			// refspec）是远端引用删除形态，同一确认门。
			"push": {DestructiveFlags: []string{"-f", "--force", "--force-with-lease", "--delete"},
				DestructiveArgs: []string{"+", ":"}},
			"filter-branch": {Destructive: true},
			// 引用删除类（tools#174）：branch -d/-D 删分支（-D 强删未合并分支，
			// 本地删除不可逆——reflog 捞回有有效期且不在所有场景可用）、
			// tag -d/--delete 删标签、remote remove/rm/delete 删远端登记
			//（rm 是 git-remote 文档化的 remove 别名）。
			"branch": {DestructiveFlags: []string{"-d", "-D", "--delete"}},
			"tag":    {DestructiveFlags: []string{"-d", "--delete"}},
			"remote": {DestructiveArgs: []string{"remove", "rm", "delete"}},
		}},
	}
}
