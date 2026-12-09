import { describe, expect, it } from "vitest";
import { fixCommands } from "./fix";

// The table shared with internal/install/fix_commands_test.go: each fix as the
// Go code writes it, and the commands the console must copy from it. No
// @types/node: hand-typed import, as in ui/tokens.test.ts.
type FS = { readFileSync(path: string, enc: "utf8"): string };
async function table(): Promise<{ fix: string; commands: string[] }[]> {
  const fs = (await import(/* @vite-ignore */ "node:" + "fs")) as FS;
  const cwd = (globalThis as unknown as { process: { cwd(): string } }).process.cwd();
  return JSON.parse(fs.readFileSync(`${cwd}/../internal/install/testdata/fix-commands.json`, "utf8"));
}

describe("fixCommands, table shared with the Go tests", () => {
  it("gives the expected commands for every fix of the server", async () => {
    const entries = await table();
    expect(entries.length).toBeGreaterThan(40);
    for (const e of entries) expect(fixCommands(e.fix), e.fix).toEqual(e.commands);
  });
});

// Fixes written by doctor (internal/install/health.go), in the server's words.
describe("fixCommands", () => {
  it("stopped container: both commands inline", () => {
    expect(fixCommands("Run sudo docker start basalith-postgres, then look at sudo docker logs --tail 50 basalith-postgres.")).toEqual([
      "sudo docker start basalith-postgres",
      "sudo docker logs --tail 50 basalith-postgres",
    ]);
  });

  it("last inventory run failed: one command, the full stop belongs to the sentence", () => {
    expect(fixCommands("Look at sudo systemctl status basalith-inventory.service.")).toEqual([
      "sudo systemctl status basalith-inventory.service",
    ]);
  });

  it("commands in parentheses, after a colon, before a linking word", () => {
    expect(fixCommands("Renew it (for example sudo certbot renew), then run sudo basalith cert reload.")).toEqual([
      "sudo certbot renew",
      "sudo basalith cert reload",
    ]);
    expect(fixCommands("Run sudo basalith install again: it recreates what is missing.")).toEqual(["sudo basalith install"]);
    expect(fixCommands("Start PgBouncer: sudo docker start basalith-pgbouncer.")).toEqual(["sudo docker start basalith-pgbouncer"]);
    expect(fixCommands("Look at sudo journalctl -u basalith-backup for the cause, then run sudo systemctl reset-failed basalith-backup.service and sudo systemctl enable --now basalith-backup.timer.")).toEqual([
      "sudo journalctl -u basalith-backup",
      "sudo systemctl reset-failed basalith-backup.service",
      "sudo systemctl enable --now basalith-backup.timer",
    ]);
  });

  it("a command with a pipe or flags is kept whole", () => {
    expect(fixCommands("Check that sshd is listening (sudo ss -tlnp | grep sshd), then run sudo basalith doctor again.")).toEqual([
      "sudo ss -tlnp | grep sshd",
      "sudo basalith doctor",
    ]);
  });

  it("sudo reboot is complete on its own, and comes first", () => {
    expect(fixCommands("Restart the server when you can (requested by libc6): sudo reboot. Automatic restart is off; to allow it: sudo basalith updates auto-reboot on.")).toEqual([
      "sudo reboot",
      "sudo basalith updates auto-reboot on",
    ]);
  });

  it("what is not a complete command stays text", () => {
    expect(fixCommands("Delete what is not a folder of root (sudo rm), then restart it.")).toEqual([]);
    expect(fixCommands("Free port 80 (sudo basalith module disable certificate --cert … --key …).")).toEqual([]);
    expect(fixCommands("Run df -h /var/lib to see it.")).toEqual([]);
  });

  it("a double quote ends a command, a placeholder is not a command", () => {
    expect(fixCommands('Check the UFW state with "sudo ufw status", then run sudo basalith install again.')).toEqual(["sudo ufw status", "sudo basalith install"]);
    expect(fixCommands('Then "sudo ufw delete <number>", from the highest number.')).toEqual([]);
  });

  it("no sudo: no command", () => {
    expect(fixCommands("Check Docker, then try again.")).toEqual([]);
    expect(fixCommands("")).toEqual([]);
  });

  it("a repeated command comes out once", () => {
    expect(fixCommands("Run sudo basalith install, or run sudo basalith install again.")).toEqual(["sudo basalith install"]);
  });
});
