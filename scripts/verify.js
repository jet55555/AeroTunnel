#!/usr/bin/env node
/**
 * AeroTunnel — 一键本地校验（跨平台，Node 18+）
 *
 * 在工作区根目录执行：node scripts/verify.js
 * 自动定位 Go 代码根（本目录或 ./aerotunnel），依次运行：
 *   frontend  internal/web/*.html 内嵌 JS / *.js 语法检查 + 自动登录 Fake DOM 回归
 *   fmt       gofmt -l（仅提示，不阻断）
 *   vet       go vet ./...
 *   test      go test ./... -count=1
 *   build     go build ./...（--fast 跳过）
 *
 * 用法：
 *   node scripts/verify.js
 *   node scripts/verify.js --fast            # 跳过 build
 *   node scripts/verify.js --only=test,vet   # 只跑指定步骤
 */
"use strict";

const fs = require("fs");
const path = require("path");
const vm = require("vm");
const { spawnSync } = require("child_process");

const ROOT = path.resolve(__dirname, "..");
const c = (code) => (s) => (process.stdout.isTTY ? `\x1b[${code}m${s}\x1b[0m` : s);
const green = c(32), yellow = c(33), red = c(31), blue = c(34);
const log = (m) => console.log(green("[verify] ") + m);
const warn = (m) => console.log(yellow("[verify] ") + m);
const err = (m) => console.log(red("[verify] ") + m);

const argv = process.argv.slice(2);
const onlyArg = argv.find((a) => a.startsWith("--only="));
const ONLY = onlyArg ? onlyArg.split("=")[1].split(",").map((s) => s.trim()) : null;
const FAST = argv.includes("--fast");
const IS_WIN = process.platform === "win32";

// ---------- 定位代码根 ----------
function findCodeRoot() {
  if (fs.existsSync(path.join(ROOT, "go.mod"))) return ROOT;
  const sub = path.join(ROOT, "aerotunnel");
  if (fs.existsSync(path.join(sub, "go.mod"))) return sub;
  return null;
}

const CODE_ROOT = findCodeRoot();

// ---------- 让 go 可被找到（本机 Go 不在系统 PATH） ----------
function ensureGo() {
  const probe = () => spawnSync("go", ["version"], { encoding: "utf8", shell: IS_WIN });
  let r = probe();
  if (r.status === 0) return true;

  const candidates = [
    process.env.GOROOT ? path.join(process.env.GOROOT, "bin") : null,
    "C:\\Program Files\\Go\\bin",
    "C:\\Go\\bin",
    process.env.LOCALAPPDATA ? path.join(process.env.LOCALAPPDATA, "Programs", "Go", "bin") : null,
  ].filter(Boolean);

  for (const dir of candidates) {
    if (!fs.existsSync(path.join(dir, IS_WIN ? "go.exe" : "go"))) continue;
    process.env.PATH = dir + path.delimiter + (process.env.PATH || "");
    r = probe();
    if (r.status === 0) {
      log(`已注入 Go 路径：${dir}`);
      return true;
    }
  }
  return false;
}

// ---------- 内嵌前端语法检查（编译脚本，不执行） ----------
function checkFrontend() {
  const webDir = path.join(CODE_ROOT, "internal", "web");
  if (!fs.existsSync(webDir)) return true;
  const files = fs.readdirSync(webDir).filter((f) => f.endsWith(".html"));
  let ok = true;
  for (const f of files) {
    const html = fs.readFileSync(path.join(webDir, f), "utf8");
    const blocks = [...html.matchAll(/<script(?:\s[^>]*)?>([\s\S]*?)<\/script>/gi)];
    let idx = 0;
    for (const m of blocks) {
      const code = m[1];
      if (!code.trim()) continue;
      idx++;
      try {
        new vm.Script(code, { filename: `${f}#script${idx}` });
      } catch (e) {
        ok = false;
        err(`${f} 第 ${idx} 个 <script> 语法错误：${e.message}`);
      }
    }
    if (idx > 0) log(`${f}: ${idx} 个脚本块语法 OK`);
  }
  const jsFiles = fs.readdirSync(webDir).filter((f) => f.endsWith(".js"));
  for (const jf of jsFiles) {
    const code = fs.readFileSync(path.join(webDir, jf), "utf8");
    try {
      new vm.Script(code, { filename: jf });
      log(`${jf}: 语法 OK`);
    } catch (e) {
      ok = false;
      err(`${jf} 语法错误：${e.message}`);
    }
  }
  // 阿瓦隆哈希登录注入脚本由 Fake DOM 回归实际执行（仅测试，不进入产物）。
  const autoLoginHarness = path.join(CODE_ROOT, "internal", "client", "testdata", "autologin_harness.js");
  const autoLoginScript = path.join(CODE_ROOT, "internal", "client", "fleet_autologin.js");
  if (fs.existsSync(autoLoginHarness) && fs.existsSync(autoLoginScript)) {
    const r = spawnSync(process.execPath, [autoLoginHarness, autoLoginScript], { cwd: CODE_ROOT, encoding: "utf8" });
    if (r.status !== 0) {
      ok = false;
      err(`fleet_autologin.js Fake DOM 行为回归失败：${(r.stderr || r.stdout || r.error || "").trim()}`);
    } else {
      log((r.stdout || "").trim() || "fleet_autologin.js Fake DOM 行为回归 OK");
    }
  }
  return ok;
}

// ---------- 步骤定义 ----------
function buildSteps() {
  const steps = [
    { name: "frontend", run: checkFrontend },
    { name: "fmt", run: checkFmt, optional: true },
    { name: "vet", cmd: "go", args: ["vet", "./..."] },
    { name: "test", cmd: "go", args: ["test", "./...", "-count=1"] },
  ];
  if (!FAST) steps.push({ name: "build", cmd: "go", args: ["build", "./..."] });
  return ONLY ? steps.filter((s) => ONLY.includes(s.name)) : steps;
}

function checkFmt() {
  const r = spawnSync("gofmt", ["-l", "."], {
    cwd: CODE_ROOT,
    encoding: "utf8",
    shell: IS_WIN,
  });
  if (r.status !== 0) {
    warn("gofmt 执行失败（跳过格式提示）");
    return true; // 仅提示
  }
  const files = (r.stdout || "").trim();
  if (files) {
    warn("以下文件未 gofmt（历史遗留，不阻断；改动这些文件时顺手格式化）：");
    files.split(/\r?\n/).forEach((f) => warn("  " + f));
  } else {
    log("gofmt 全部干净");
  }
  return true; // 仅提示，不阻断
}

function runStep(step) {
  if (step.run) {
    log(blue(`▶ ${step.name}`));
    return step.run();
  }
  log(blue(`▶ ${step.name}`) + `  (${step.cmd} ${step.args.join(" ")})`);
  const r = spawnSync(step.cmd, step.args, {
    cwd: CODE_ROOT,
    stdio: "inherit",
    shell: IS_WIN,
  });
  return r.status === 0;
}

function main() {
  console.log("");
  if (!CODE_ROOT) {
    err("未找到 go.mod（期望在 " + ROOT + " 或 " + path.join(ROOT, "aerotunnel") + "）");
    process.exit(1);
  }
  log(`代码根：${CODE_ROOT}`);
  if (!ensureGo()) {
    err("找不到 go 可执行文件。请把 Go 的 bin 目录加入 PATH，或修改本脚本的候选路径。");
    process.exit(1);
  }

  const steps = buildSteps();
  const failed = [];
  for (const step of steps) {
    if (!runStep(step)) failed.push(step.name);
  }

  console.log("");
  if (failed.length === 0) {
    log(`🎉 全部通过 (${steps.map((s) => s.name).join(" / ")}) — 可安全交付`);
    process.exit(0);
  }
  err("💥 失败步骤: " + failed.join(", "));
  warn("修复建议：单独运行失败项查看完整报错，最小化修复后重跑本脚本");
  process.exit(1);
}

main();
