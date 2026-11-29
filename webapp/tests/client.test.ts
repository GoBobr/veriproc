import { describe, it, expect } from "vitest";
import { ConsoleClient } from "../src/api/client";

function mockFetch(handler: (input: RequestInfo, init?: RequestInit) => Response) {
  return (input: RequestInfo, init?: RequestInit) => Promise.resolve(handler(input, init));
}

function jsonOk(body: unknown): Response {
  return new Response(JSON.stringify(body), {
    status: 200,
    headers: { "Content-Type": "application/json" },
  });
}

describe("ConsoleClient", () => {
  it("attaches the bearer token", async () => {
    let seen: Headers | null = null;
    globalThis.fetch = mockFetch((_input, init) => {
      seen = new Headers(init?.headers);
      return jsonOk({ items: [], ui: { refresh_interval_ms: 5000 } });
    }) as typeof fetch;
    const c = new ConsoleClient("tok");
    await c.instances();
    expect(seen!.get("Authorization")).toBe("Bearer tok");
  });

  it("throws on non-OK and surfaces server message", async () => {
    globalThis.fetch = mockFetch(() =>
      new Response(JSON.stringify({ error: { message: "boom" } }), {
        status: 500,
        headers: { "Content-Type": "application/json" },
      })
    ) as typeof fetch;
    const c = new ConsoleClient("tok");
    await expect(c.instances()).rejects.toThrow(/boom/);
  });

  it("encodes path segments", async () => {
    let url = "";
    globalThis.fetch = mockFetch((input) => {
      url = String(input);
      return jsonOk({});
    }) as typeof fetch;
    const c = new ConsoleClient("tok");
    await c.getTask("inst with space", "task/slash");
    expect(url).toContain("inst%20with%20space");
    expect(url).toContain("task%2Fslash");
  });

  it("stationConfig fetches the resolved config document", async () => {
    let url = "";
    let method = "";
    let auth: string | null = null;
    globalThis.fetch = mockFetch((input, init) => {
      url = String(input);
      method = init?.method ?? "GET";
      auth = new Headers(init?.headers).get("Authorization");
      return jsonOk({
        station_id: "scecli",
        content_hash: "sha256:abc",
        config_yaml: "execution:\n",
      });
    }) as typeof fetch;
    const c = new ConsoleClient("tok");
    const res = await c.stationConfig("eucent", "scecli");
    expect(method).toBe("GET");
    expect(auth).toBe("Bearer tok");
    expect(url).toBe("/api/console/instances/eucent/stations/scecli/config");
    expect(res.station_id).toBe("scecli");
    expect(res.config_yaml).toContain("execution");
  });

  it("deleteTask hits the relay with optional dry_run", async () => {
    const urls: string[] = [];
    const methods: string[] = [];
    globalThis.fetch = mockFetch((input, init) => {
      urls.push(String(input));
      methods.push(init?.method ?? "GET");
      return jsonOk({ dry_run: true, counts: { tasks: 1 } });
    }) as typeof fetch;
    const c = new ConsoleClient("tok");
    await c.deleteTask("i1", "t1");
    await c.deleteTask("i1", "t1", true);
    expect(methods).toEqual(["DELETE", "DELETE"]);
    expect(urls[0]).toBe("/api/console/instances/i1/tasks/t1");
    expect(urls[1]).toBe("/api/console/instances/i1/tasks/t1?dry_run=true");
  });

  it("deleteRun hits the run relay with path and dry_run", async () => {
    const urls: string[] = [];
    globalThis.fetch = mockFetch((input) => {
      urls.push(String(input));
      return jsonOk({ dry_run: true, counts: { runs: 1 } });
    }) as typeof fetch;
    const c = new ConsoleClient("tok");
    await c.deleteRun("i1", "t1", 2);
    await c.deleteRun("i1", "t1", 2, true);
    expect(urls[0]).toBe("/api/console/instances/i1/tasks/t1/runs/2");
    expect(urls[1]).toBe("/api/console/instances/i1/tasks/t1/runs/2?dry_run=true");
  });

  it("cancelAllRuns posts to the station sweep with optional reason", async () => {
    let url = "";
    let method = "";
    let body: unknown;
    globalThis.fetch = mockFetch((input, init) => {
      url = String(input);
      method = init?.method ?? "GET";
      body = init?.body ? JSON.parse(String(init.body)) : null;
      return jsonOk({
        station_id: "map-1c",
        cancelled: 2,
        skipped: 1,
        failed: 0,
      });
    }) as typeof fetch;
    const c = new ConsoleClient("tok");
    const res = await c.cancelAllRuns("i1", "map-1c");
    expect(method).toBe("POST");
    expect(url).toBe("/api/console/instances/i1/stations/map-1c/cancel-all");
    expect(body).toEqual({});
    expect(res.cancelled).toBe(2);

    const res2 = await c.cancelAllRuns("i1", "map-1c", "all wrong");
    expect(body).toEqual({ reason: "all wrong" });
    expect(res2.skipped).toBe(1);
  });
});
