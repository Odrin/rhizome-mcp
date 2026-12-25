import { test as base, expect } from "@playwright/test";
import {
  spawn,
  spawnSync,
  type ChildProcessWithoutNullStreams,
} from "node:child_process";
import { mkdtemp, mkdir, rm, stat } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { createInterface } from "node:readline";

const root = path.resolve(
  path.dirname(fileURLToPath(import.meta.url)),
  "../../../../..",
);
const deadline = 30_000;
type Kind = "empty" | "seeded" | "100" | "101";

function command(binary: string, args: string[], cwd: string) {
  const result = spawnSync(binary, args, {
    cwd,
    encoding: "utf8",
    timeout: deadline,
  });
  if (result.status !== 0)
    throw new Error(`command failed: ${result.stderr || result.error}`);
}

class MCP {
  private next = 0;
  private pending = new Map<
    number,
    { resolve: (v: any) => void; reject: (e: Error) => void }
  >();
  constructor(readonly child: ChildProcessWithoutNullStreams) {
    createInterface({ input: child.stdout }).on("line", (line) => {
      const message = JSON.parse(line);
      const waiter = this.pending.get(message.id);
      if (!waiter) return;
      this.pending.delete(message.id);
      if (message.error)
        waiter.reject(new Error(JSON.stringify(message.error)));
      else waiter.resolve(message.result);
    });
    child.on("error", () => {
      for (const waiter of this.pending.values())
        waiter.reject(new Error("MCP process failed to start"));
      this.pending.clear();
    });
    child.on("exit", () => {
      for (const waiter of this.pending.values())
        waiter.reject(new Error("MCP process exited"));
      this.pending.clear();
    });
  }
  request(method: string, params: object): Promise<any> {
    const id = ++this.next;
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => {
        this.pending.delete(id);
        reject(new Error(`MCP ${method} timed out`));
      }, deadline);
      this.pending.set(id, {
        resolve: (value) => {
          clearTimeout(timer);
          resolve(value);
        },
        reject: (error) => {
          clearTimeout(timer);
          reject(error);
        },
      });
      this.child.stdin.write(
        JSON.stringify({ jsonrpc: "2.0", id, method, params }) + "\n",
      );
    });
  }
  async init() {
    await this.request("initialize", {
      protocolVersion: "2025-11-25",
      capabilities: {},
      clientInfo: { name: "board-baseline", version: "1" },
    });
    this.child.stdin.write(
      JSON.stringify({ jsonrpc: "2.0", method: "notifications/initialized" }) +
        "\n",
    );
  }
  async call(name: string, args: object) {
    const result = await this.request("tools/call", { name, arguments: args });
    if (result.isError)
      throw new Error(`${name}: ${JSON.stringify(result.content)}`);
    return result.structuredContent;
  }
}

async function stop(child?: ChildProcessWithoutNullStreams) {
  if (!child) return;
  child.stdin.end();
  if (child.exitCode !== null || child.signalCode !== null || !child.pid) {
    child.stdin.destroy();
    child.stdout.destroy();
    child.stderr.destroy();
    return;
  }
  const exited = new Promise<void>((resolve) =>
    child.once("exit", () => resolve()),
  );
  child.kill("SIGTERM");
  const timer = setTimeout(() => child.kill("SIGKILL"), 2000);
  await exited;
  clearTimeout(timer);
  child.stdout.destroy();
  child.stderr.destroy();
}

export class BoardFixture {
  private mcp?: MCP;
  private server?: ChildProcessWithoutNullStreams;
  private ref = "";
  url = "";
  private constructor(
    readonly dir: string,
    readonly binary: string,
  ) {}
  static async create(
    binary: string,
    kind: Kind,
    failSetup = false,
    observe?: (dir: string, children: ChildProcessWithoutNullStreams[]) => void,
  ) {
    const dir = await mkdtemp(path.join(tmpdir(), "rhizome-board-e2e-"));
    const fixture = new BoardFixture(dir, binary);
    try {
      const project = path.join(dir, "project"),
        data = path.join(dir, "data");
      await mkdir(project);
      await mkdir(data);
      command(binary, ["--data-root", data, "init"], project);
      const child = spawn(binary, ["--data-root", data, "serve"], {
        cwd: project,
        stdio: "pipe",
      });
      child.stderr.resume();
      fixture.mcp = new MCP(child);
      await fixture.mcp.init();
      fixture.ref = (
        await fixture.mcp.call("open_project", { project_root: project })
      ).project_ref;
      if (kind === "seeded") {
        await fixture.plan(
          [
            {
              ref: "epic",
              type: "epic",
              title: "Payments v2",
              status: "open",
              priority: "high",
            },
            {
              ref: "t1",
              type: "task",
              parent_ref: "epic",
              title: "Add payment provider abstraction",
              status: "ready",
              priority: "high",
            },
            {
              ref: "t2",
              type: "task",
              parent_ref: "epic",
              title: "Rate-limit webhook retries",
              status: "ready",
              priority: "medium",
            },
            {
              ref: "t3",
              type: "task",
              parent_ref: "epic",
              title: "Migrate invoices table",
              status: "blocked",
              priority: "high",
              blocked_reason: "waiting for the agreed maintenance window",
            },
            {
              ref: "t4",
              type: "task",
              parent_ref: "epic",
              title: "Update payment API docs",
              status: "ready",
              priority: "low",
            },
            {
              ref: "t5",
              type: "bug",
              title: "Fix rounding error in refunds",
              status: "ready",
              priority: "critical",
            },
          ],
          [{ source_ref: "t1", target_ref: "t2", type: "blocks" }],
        );
        await fixture.call("claim_issue", {
          issue_id: "ISSUE-2",
          lease_seconds: 900,
          resources: [{ kind: "directory", path: "internal/payments" }],
        });
        await fixture.call("claim_issue", {
          issue_id: "ISSUE-6",
          lease_seconds: 900,
        });
      } else if (kind !== "empty") {
        const count = Number(kind);
        for (let offset = 0; offset < count; offset += 50) {
          await fixture.plan(
            Array.from({ length: Math.min(50, count - offset) }, (_, i) => ({
              ref: `i${offset + i}`,
              type: "task",
              title: `Baseline item ${String(offset + i + 1).padStart(3, "0")}`,
              status: "ready",
            })),
            [],
          );
        }
      }
      fixture.server = spawn(
        binary,
        [
          "--data-root",
          data,
          "board",
          "--serve",
          "--http-address",
          "127.0.0.1:0",
        ],
        { cwd: project, stdio: "pipe" },
      );
      let stderr = "";
      fixture.server.stderr.on("data", (b) => {
        stderr += b.toString();
      });
      fixture.url = await new Promise<string>((resolve, reject) => {
        const timer = setTimeout(
          () => reject(new Error(`board startup timed out: ${stderr}`)),
          deadline,
        );
        fixture.server!.once("error", (error) => {
          clearTimeout(timer);
          reject(error);
        });
        fixture.server!.once("exit", () => {
          clearTimeout(timer);
          reject(new Error(`board exited: ${stderr}`));
        });
        createInterface({ input: fixture.server!.stdout }).once(
          "line",
          (line) => {
            clearTimeout(timer);
            if (!/^http:\/\/127\.0\.0\.1:\d+\/?$/.test(line.trim()))
              reject(new Error(`invalid board URL: ${line}`));
            else resolve(line.trim().replace(/\/$/, ""));
          },
        );
      });
      if (failSetup) {
        observe?.(dir, [child, fixture.server]);
        throw new Error("induced setup failure");
      }
      return fixture;
    } catch (error) {
      await fixture.close();
      throw error;
    }
  }
  async call(name: string, args: object) {
    return this.mcp!.call(name, { project_ref: this.ref, ...args });
  }
  async plan(issues: object[], relations: object[]) {
    await this.call("apply_issue_plan", {
      idempotency_key: `baseline-${Date.now()}-${Math.random()}`,
      issues,
      relations,
      decisions: [],
    });
  }
  async close() {
    await stop(this.server);
    await stop(this.mcp?.child);
    await rm(this.dir, { recursive: true, force: true });
  }
}

type Worker = { binary: string };
export const test = base.extend<{}, Worker>({
  binary: [
    async ({}, use) => {
      const prebuilt = process.env.BOARD_TEST_BINARY;
      if (prebuilt) {
        await stat(prebuilt);
        await use(prebuilt);
        return;
      }
      const isPreview =
        (process.env.BOARD_TEST_RENDERER ?? "preview") === "preview";
      const dir = await mkdtemp(path.join(tmpdir(), "rhizome-board-build-"));
      const binary = path.join(
        dir,
        process.platform === "win32" ? "rhizome-mcp.exe" : "rhizome-mcp",
      );
      try {
        const result = spawnSync(
          "go",
          [
            "build",
            ...(isPreview ? ["-tags=boardpreview"] : []),
            "-trimpath",
            "-o",
            binary,
            ".",
          ],
          {
            cwd: root,
            env: { ...process.env, CGO_ENABLED: "0" },
            encoding: "utf8",
            timeout: 120_000,
          },
        );
        if (result.status !== 0)
          throw new Error(`build failed: ${result.stderr || result.error}`);
        await stat(binary);
        await use(binary);
      } finally {
        await rm(dir, { recursive: true, force: true });
      }
    },
    { scope: "worker" },
  ],
});
export { expect, root };
