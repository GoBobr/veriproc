import { describe, it, expect, beforeEach, afterEach, vi } from "vitest";
import { render, screen, fireEvent, waitFor, cleanup } from "@testing-library/preact";
import { TaskPage } from "../src/pages/TaskPage";
import { AuthProvider } from "../src/state/auth";
import type { TreeEntry } from "../src/api/types";

function json(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

const LOG_BODY = "0123456789abcdefghij";

const treeEntries: TreeEntry[] = [
  {
    name: "escape",
    path: "escape",
    is_dir: false,
    size: 0,
    mod_time: "2026-01-01T00:00:00Z",
    kind: "symlink",
    symlink_target: "/etc/passwd",
    symlink_escapes: true,
  },
  {
    name: "a.txt",
    path: "a.txt",
    is_dir: false,
    size: 20,
    mod_time: "2026-01-01T00:00:00Z",
    kind: "text",
  },
  {
    name: "app.log",
    path: "app.log",
    is_dir: false,
    size: 20,
    mod_time: "2026-01-01T00:00:00Z",
    kind: "log",
  },
  {
    name: "data.bin",
    path: "data.bin",
    is_dir: false,
    size: 12345,
    mod_time: "2026-01-01T00:00:00Z",
    kind: "unknown",
  },
  {
    name: "other.bin",
    path: "other.bin",
    is_dir: false,
    size: 99,
    mod_time: "2026-02-03T04:05:06Z",
    kind: "unknown",
  },
];

interface APICalls {
  urls: string[];
  search: Array<{ path: string; q: string; cursor: string | null; direction: string | null }>;
  preview: Array<{ path: string; mode: string | null; offset: string | null; limit: string | null; around: string | null }>;
}

const NEEDLE_MATCHES = [
  { byte_offset: 15, line_number: 2, text: "first needle here" },
  { byte_offset: 200, line_number: 5, text: "another Needle" },
  { byte_offset: 400, line_number: 9, text: "third needle" },
];

const SAME_WINDOW_START = 100;
const SAME_CONTENT = "line 1 context\nsame keyword one\nsame keyword two\nline 4 context\n";
const SAME_MATCHES = [
  {
    byte_offset: SAME_WINDOW_START + SAME_CONTENT.indexOf("same keyword one"),
    line_number: 2,
    text: "same keyword one",
  },
  {
    byte_offset: SAME_WINDOW_START + SAME_CONTENT.indexOf("same keyword two"),
    line_number: 3,
    text: "same keyword two",
  },
];

const AROUND_TARGETS: Record<number, { before: string; text: string; after: string }> = {
  15: { before: "line 1 context\n", text: "first needle here", after: "line 3 context\n" },
  30: { before: "line 2 context\n", text: "second line only", after: "line 4 context\n" },
  70: { before: "line 6 context\n", text: "slow match", after: "line 8 context\n" },
  200: { before: "line 4 context\n", text: "another Needle", after: "line 6 context\n" },
  400: { before: "line 8 context\n", text: "third needle", after: "line 10 context\n" },
};

function installFetch(): APICalls {
  const calls: APICalls = { urls: [], search: [], preview: [] };
  const pageSize = 8;
  const handler = (input: RequestInfo): Response | Promise<Response> => {
    const raw = String(input);
    const url = new URL(raw, "http://console");
    calls.urls.push(raw);
    if (url.pathname.endsWith("/tasks/t-1") && !url.pathname.includes("/runs")) {
      return json({
        task_id: "t-1",
        station_id: "s1",
        state: "complete",
        created_at: "2026-01-01T00:00:00Z",
      });
    }
    if (url.pathname.endsWith("/tasks/t-1/runs")) {
      return json({
        items: [{
          run_id: "r-1",
          task_id: "t-1",
          retry_index: 0,
          state: "complete",
          created_at: "2026-01-01T00:00:00Z",
          execution_node: "node1",
        }],
      });
    }
    if (url.pathname.endsWith("/artifacts")) return json({ items: [] });
    if (url.pathname.endsWith("/tree")) {
      return json({ working_root: "/work/run", path: url.searchParams.get("path") ?? "", entries: treeEntries });
    }
    if (url.pathname.endsWith("/file")) {
      const path = url.searchParams.get("path") ?? "";
      const mode = url.searchParams.get("mode");
      const offsetRaw = url.searchParams.get("offset");
      const limitRaw = url.searchParams.get("limit");
      const aroundRaw = url.searchParams.get("around");
      calls.preview.push({ path, mode, offset: offsetRaw, limit: limitRaw, around: aroundRaw });
      if (aroundRaw !== null) {
        const around = Number(aroundRaw);
        if (around === SAME_MATCHES[0].byte_offset || around === SAME_MATCHES[1].byte_offset) {
          return json({
            working_root: "/work/run",
            path,
            kind: path.endsWith(".txt") ? "text" : "log",
            size: 1000,
            mod_time: "2026-01-01T00:00:00Z",
            offset: SAME_WINDOW_START,
            mode: "around",
            truncated: true,
            bytes_returned: SAME_CONTENT.length,
            content: SAME_CONTENT,
            around_offset: around - SAME_WINDOW_START,
          });
        }
        const target = AROUND_TARGETS[around] ?? {
          before: "context before\n",
          text: "matched line",
          after: "context after\n",
        };
        const content = target.before + target.text + "\n" + target.after;
        return json({
          working_root: "/work/run",
          path,
          kind: path.endsWith(".txt") ? "text" : "log",
          size: Math.max(1000, around + content.length + 100),
          mod_time: "2026-01-01T00:00:00Z",
          offset: around - target.before.length,
          mode: "around",
          truncated: true,
          bytes_returned: content.length,
          content,
          around_offset: target.before.length,
        });
      }
      if (path === "data.bin") {
        return json({
          working_root: "/work/run",
          path,
          kind: "binary",
          size: 12345,
          mod_time: "2026-01-01T00:00:00Z",
          created_at: "2026-01-02T03:04:05.123456Z",
          offset: 0,
          mode: "head",
          truncated: false,
          bytes_returned: 0,
          reason: "binary content; preview not rendered",
        });
      }
      if (path === "other.bin") {
        return json({
          working_root: "/work/run",
          path,
          kind: "binary",
          size: 99,
          mod_time: "2026-02-03T04:05:06.789012Z",
          offset: 0,
          mode: "head",
          truncated: false,
          bytes_returned: 0,
          reason: "binary content; preview not rendered",
        });
      }
      // Text/log fixture backed by LOG_BODY.
      let start: number;
      let limit: number;
      if (offsetRaw !== null) {
        start = Number(offsetRaw);
        limit = Number(limitRaw ?? pageSize);
      } else if (mode === "tail") {
        start = Math.max(0, LOG_BODY.length - pageSize);
        limit = pageSize;
      } else {
        start = 0;
        limit = pageSize;
      }
      const content = LOG_BODY.slice(start, start + limit);
      return json({
        working_root: "/work/run",
        path,
        kind: path.endsWith(".txt") ? "text" : "log",
        size: LOG_BODY.length,
        mod_time: "2026-01-01T00:00:00Z",
        offset: start,
        mode: mode ?? "head",
        truncated: start > 0 || start + content.length < LOG_BODY.length,
        bytes_returned: content.length,
        content,
      });
    }
    if (url.pathname.endsWith("/search")) {
      const path = url.searchParams.get("path") ?? "";
      const q = url.searchParams.get("q") ?? "";
      const cursor = url.searchParams.get("cursor");
      const direction = url.searchParams.get("direction");
      calls.search.push({ path, q, cursor, direction });
      if (q === "needle") {
        if (direction === "backward") {
          return json({
            working_root: "/work/run",
            path,
            query: q,
            matches: [...NEEDLE_MATCHES].reverse(),
            size: LOG_BODY.length,
            mod_time: "2026-01-01T00:00:00Z",
          });
        }
        if (cursor === "p2") {
          return json({
            working_root: "/work/run",
            path,
            query: q,
            matches: [NEEDLE_MATCHES[2]],
            size: LOG_BODY.length,
            mod_time: "2026-01-01T00:00:00Z",
          });
        }
        return json({
          working_root: "/work/run",
          path,
          query: q,
          matches: [NEEDLE_MATCHES[0], NEEDLE_MATCHES[1]],
          next_cursor: "p2",
          size: LOG_BODY.length,
          mod_time: "2026-01-01T00:00:00Z",
        });
      }
      if (q === "second") {
        return json({
          working_root: "/work/run",
          path,
          query: q,
          matches: [{ byte_offset: 30, line_number: 3, text: "second line only" }],
          size: LOG_BODY.length,
          mod_time: "2026-01-01T00:00:00Z",
        });
      }
      if (q === "same") {
        return json({
          working_root: "/work/run",
          path,
          query: q,
          matches: direction === "backward" ? [...SAME_MATCHES].reverse() : SAME_MATCHES,
          size: 1000,
          mod_time: "2026-01-01T00:00:00Z",
        });
      }
      if (q === "slow") {
        return new Promise<Response>((resolve) => {
          setTimeout(() => {
            resolve(json({
              working_root: "/work/run",
              path,
              query: q,
              matches: [{ byte_offset: 70, line_number: 7, text: "slow match" }],
              size: LOG_BODY.length,
              mod_time: "2026-01-01T00:00:00Z",
            }));
          }, 300);
        });
      }
      if (q === "changing") {
        if (cursor === "c2") {
          return json({ error: { message: "console: file changed during search" } }, 409);
        }
        const prior = calls.search.filter((c) => c.q === "changing").length;
        if (prior === 1) {
          return json({
            working_root: "/work/run",
            path,
            query: q,
            matches: [{ byte_offset: 0, line_number: 1, text: "old match" }],
            next_cursor: "c2",
            size: LOG_BODY.length,
            mod_time: "2026-01-01T00:00:00Z",
          });
        }
        return json({
          working_root: "/work/run",
          path,
          query: q,
          matches: [{ byte_offset: 0, line_number: 1, text: "fresh match" }],
          size: LOG_BODY.length,
          mod_time: "2026-01-01T00:00:01Z",
        });
      }
      return json({
        working_root: "/work/run",
        path,
        query: q,
        matches: [],
        size: LOG_BODY.length,
        mod_time: "2026-01-01T00:00:00Z",
      });
    }
    return json({});
  };
  globalThis.fetch = ((input: RequestInfo) => Promise.resolve(handler(input))) as typeof fetch;
  return calls;
}

function renderPage() {
  return render(
    <AuthProvider initial={{ token: "tok", subject: "op", role: "operator" }}>
      <TaskPage instanceID="i1" taskID="t-1" initialRetry={0} />
    </AuthProvider>
  );
}

async function selectAppLog(): Promise<HTMLElement> {
  const log = await waitFor(() => {
    const el = document.querySelector('.tree-pane li[data-entry="app.log"]') as HTMLElement | null;
    if (!el) throw new Error("app.log not rendered");
    return el;
  });
  fireEvent.click(log);
  await screen.findByLabelText("search log lines");
  return log;
}

async function waitForLineNumber(line: number) {
  await waitFor(() => {
    const el = document.querySelector('[data-testid="match-line-number"]') as HTMLElement | null;
    if (!el || !el.textContent?.includes(`line ${line}`)) {
      throw new Error(`line number ${line} not shown (got ${el?.textContent ?? "none"})`);
    }
  }, { timeout: 2000 });
}

beforeEach(() => {
  vi.restoreAllMocks();
});

afterEach(() => {
  cleanup();
});

describe("TaskPage run browser tree", () => {
  it("shows escaping symlink target and does not follow it", async () => {
    const calls = installFetch();
    renderPage();
    const entry = await waitFor(() => {
      const el = document.querySelector('.tree-pane li[data-entry="escape"]') as HTMLElement | null;
      if (!el) throw new Error("tree entry not rendered");
      return el;
    });
    expect(entry.textContent).toContain("/etc/passwd");
    expect(entry.textContent).toContain("outside working root");
    fireEvent.click(entry);
    const info = await waitFor(() => {
      const el = document.querySelector('[data-testid="symlink-info"]') as HTMLElement | null;
      if (!el) throw new Error("symlink info not rendered");
      return el;
    });
    expect(info.textContent).toContain("/etc/passwd");
    expect(info.textContent).toContain("not followed");
    expect(calls.preview.some((p) => p.path === "escape")).toBe(false);
  });

  it("shows binary size and creation time, falling back to modification time", async () => {
    installFetch();
    renderPage();
    const dataBin = await waitFor(() => {
      const el = document.querySelector('.tree-pane li[data-entry="data.bin"]') as HTMLElement | null;
      if (!el) throw new Error("data.bin not rendered");
      return el;
    });
    fireEvent.click(dataBin);
    const meta = await waitFor(() => {
      const el = document.querySelector('[data-testid="binary-meta"]') as HTMLElement | null;
      if (!el) throw new Error("binary meta not rendered");
      return el;
    });
    expect(meta.textContent).toContain("size: 12345 bytes");
    expect(meta.textContent).toContain("created:");
    expect(meta.textContent).toContain("2026-01-02T03:04:05.123Z");

    const otherBin = document.querySelector('.tree-pane li[data-entry="other.bin"]') as HTMLElement;
    fireEvent.click(otherBin);
    await waitFor(() => {
      const el = document.querySelector('[data-testid="binary-meta"]') as HTMLElement | null;
      if (!el || !el.textContent?.includes("other") && !el.textContent?.includes("99")) {
        if (!el || !el.textContent?.includes("99")) throw new Error("other binary not loaded");
      }
    });
    const meta2 = document.querySelector('[data-testid="binary-meta"]') as HTMLElement;
    expect(meta2.textContent).toContain("size: 99 bytes");
    expect(meta2.textContent).toContain("modified:");
    expect(meta2.textContent).toContain("2026-02-03T04:05:06.789Z");
  });

  it("loads more in head mode by appending windows until end of file", async () => {
    const calls = installFetch();
    renderPage();
    const aTxt = await waitFor(() => {
      const el = document.querySelector('.tree-pane li[data-entry="a.txt"]') as HTMLElement | null;
      if (!el) throw new Error("a.txt not rendered");
      return el;
    });
    fireEvent.click(aTxt);
    await waitFor(() => {
      const pre = document.querySelector('[data-testid="preview-content"]');
      if (!pre || pre.textContent !== "01234567") throw new Error("initial head window not rendered");
    });
    expect(screen.getByText("truncated")).toBeInTheDocument();
    fireEvent.click(screen.getByTestId("load-more"));
    await waitFor(() => {
      const pre = document.querySelector('[data-testid="preview-content"]');
      if (!pre || pre.textContent !== "0123456789abcdef") throw new Error("second window not appended");
    });
    fireEvent.click(screen.getByTestId("load-more"));
    await waitFor(() => {
      const pre = document.querySelector('[data-testid="preview-content"]');
      if (!pre || pre.textContent !== LOG_BODY) throw new Error("final window not appended");
    });
    expect(screen.queryByTestId("load-more")).not.toBeInTheDocument();
    expect(screen.queryByText("truncated")).not.toBeInTheDocument();
    expect(screen.getByTestId("end-of-file")).toBeInTheDocument();
    const loads = calls.preview.filter((p) => p.path === "a.txt" && p.offset !== null);
    expect(loads.map((p) => p.offset)).toEqual(["8", "16"]);
    expect(Number(loads[0].limit)).toBeLessThanOrEqual(8);
  });

  it("loads more in tail mode by prepending windows until start of file", async () => {
    const calls = installFetch();
    renderPage();
    const log = await waitFor(() => {
      const el = document.querySelector('.tree-pane li[data-entry="app.log"]') as HTMLElement | null;
      if (!el) throw new Error("app.log not rendered");
      return el;
    });
    fireEvent.click(log);
    await waitFor(() => {
      const pre = document.querySelector('[data-testid="preview-content"]');
      if (!pre || pre.textContent !== "cdefghij") throw new Error("initial tail window not rendered");
    });
    expect(screen.getByText("truncated")).toBeInTheDocument();
    fireEvent.click(screen.getByTestId("load-more"));
    await waitFor(() => {
      const pre = document.querySelector('[data-testid="preview-content"]');
      if (!pre || pre.textContent !== "456789abcdefghij") throw new Error("preceding window not prepended");
    });
    fireEvent.click(screen.getByTestId("load-more"));
    await waitFor(() => {
      const pre = document.querySelector('[data-testid="preview-content"]');
      if (!pre || pre.textContent !== LOG_BODY) throw new Error("full file not assembled");
    });
    expect(screen.queryByTestId("load-more")).not.toBeInTheDocument();
    expect(screen.queryByText("truncated")).not.toBeInTheDocument();
    expect(screen.getByTestId("start-of-file")).toBeInTheDocument();
    const loads = calls.preview.filter((p) => p.path === "app.log" && p.offset !== null);
    expect(loads.map((p) => p.offset)).toEqual(["4", "0"]);
  });

  it("searches the whole file dynamically in filtered mode, highlights matches and paginates", async () => {
    const calls = installFetch();
    renderPage();
    const log = await waitFor(() => {
      const el = document.querySelector('.tree-pane li[data-entry="app.log"]') as HTMLElement | null;
      if (!el) throw new Error("app.log not rendered");
      return el;
    });
    fireEvent.click(log);
    const input = await screen.findByLabelText("search log lines");
    fireEvent.click(screen.getByLabelText("filter"));
    fireEvent.input(input, { target: { value: "needle" } });

    const results = await waitFor(() => {
      const el = document.querySelector('[data-testid="log-search-results"]') as HTMLElement | null;
      if (!el) throw new Error("search results not rendered");
      return el;
    }, { timeout: 2000 });
    expect(calls.search.filter((c) => c.q === "needle")).toHaveLength(1);
    expect(results.textContent).toContain("first needle here");
    expect(results.textContent).toContain("another Needle");
    expect(results.querySelectorAll("mark")).toHaveLength(2);
    // Only matching lines are displayed, not the normal preview content.
    expect(document.querySelector('[data-testid="preview-content"]')).toBeNull();
    expect(document.body.textContent).not.toContain("01234567");

    fireEvent.click(screen.getByTestId("load-more-matches"));
    await waitFor(() => {
      const el = document.querySelector('[data-testid="log-search-results"]');
      if (!el || !el.textContent?.includes("third needle")) throw new Error("next match page not loaded");
    });
    expect(calls.search.some((c) => c.cursor === "p2")).toBe(true);

    fireEvent.input(input, { target: { value: "second" } });
    await waitFor(() => {
      const el = document.querySelector('[data-testid="log-search-results"]');
      if (!el || !el.textContent?.includes("second line only")) throw new Error("new query results not rendered");
    }, { timeout: 2000 });
    expect(document.body.textContent).not.toContain("first needle here");
    expect(screen.queryByTestId("load-more-matches")).not.toBeInTheDocument();

    fireEvent.input(input, { target: { value: "zzz" } });
    await waitFor(() => {
      expect(screen.getByText("no matching lines")).toBeInTheDocument();
    }, { timeout: 2000 });

    // Clearing the query restores the normal preview.
    fireEvent.input(input, { target: { value: "" } });
    await waitFor(() => {
      expect(document.querySelector('[data-testid="preview-content"]')).toBeTruthy();
    }, { timeout: 2000 });
  });

  it("clears the search filter with the inline × button", async () => {
    installFetch();
    renderPage();
    const log = await waitFor(() => {
      const el = document.querySelector('.tree-pane li[data-entry="app.log"]') as HTMLElement | null;
      if (!el) throw new Error("app.log not rendered");
      return el;
    });
    fireEvent.click(log);
    const input = await screen.findByLabelText("search log lines") as HTMLInputElement;
    fireEvent.click(screen.getByLabelText("filter"));
    expect(screen.queryByLabelText("clear search")).not.toBeInTheDocument();
    fireEvent.input(input, { target: { value: "needle" } });
    await waitFor(() => {
      const el = document.querySelector('[data-testid="log-search-results"]');
      if (!el) throw new Error("search results not rendered");
    }, { timeout: 2000 });
    const clear = screen.getByLabelText("clear search");
    expect(clear.textContent).toBe("×");
    fireEvent.click(clear);
    expect(input.value).toBe("");
    expect(screen.queryByLabelText("clear search")).not.toBeInTheDocument();
    expect(document.querySelector('[data-testid="log-search-results"]')).toBeNull();
    await waitFor(() => {
      expect(document.querySelector('[data-testid="preview-content"]')).toBeTruthy();
    });
  });

  it("restarts search when the file changes between result pages", async () => {
    const calls = installFetch();
    renderPage();
    const log = await waitFor(() => {
      const el = document.querySelector('.tree-pane li[data-entry="app.log"]') as HTMLElement | null;
      if (!el) throw new Error("app.log not rendered");
      return el;
    });
    fireEvent.click(log);
    const input = await screen.findByLabelText("search log lines");
    fireEvent.click(screen.getByLabelText("filter"));
    fireEvent.input(input, { target: { value: "changing" } });
    await waitFor(() => {
      const el = document.querySelector('[data-testid="log-search-results"]');
      if (!el || !el.textContent?.includes("old match")) throw new Error("initial result not rendered");
    }, { timeout: 2000 });
    fireEvent.click(screen.getByTestId("load-more-matches"));
    await waitFor(() => {
      const el = document.querySelector('[data-testid="log-search-results"]');
      if (!el || !el.textContent?.includes("fresh match")) throw new Error("search did not restart");
    }, { timeout: 2000 });
    expect(calls.search.filter((c) => c.q === "changing")).toHaveLength(3);
  });

  it("defaults to unfiltered search over the ordinary log with highlight, line number and bounded window", async () => {
    const calls = installFetch();
    const scrollSpy = vi.fn();
    const originalScroll = (HTMLElement.prototype as unknown as { scrollIntoView?: unknown }).scrollIntoView;
    (HTMLElement.prototype as unknown as { scrollIntoView: unknown }).scrollIntoView = scrollSpy;
    try {
      renderPage();
      await selectAppLog();
      const filter = screen.getByLabelText("filter") as HTMLInputElement;
      const input = screen.getByLabelText("search log lines") as HTMLInputElement;
      expect(filter.checked).toBe(false);
      expect(input.closest(".log-search-controls")?.contains(filter)).toBe(true);
      expect(input.compareDocumentPosition(filter) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
      const prev = screen.getByLabelText("previous match") as HTMLButtonElement;
      expect(prev.disabled).toBe(true);

      fireEvent.input(input, { target: { value: "needle" } });
      await waitFor(() => {
        const pre = document.querySelector('[data-testid="preview-content"]');
        if (!pre || !pre.textContent?.includes("line 1 context") || !pre.textContent?.includes("first needle here")) {
          throw new Error("unfiltered match window not rendered");
        }
      }, { timeout: 2000 });
      expect(document.querySelector('[data-testid="log-search-results"]')).toBeNull();
      await waitForLineNumber(2);
      expect(document.querySelector("mark.current-match")?.textContent).toBe("needle");
      expect(typeof (document.querySelector("mark.current-match") as HTMLElement).scrollIntoView).toBe("function");
      expect(calls.preview.some((p) => p.path === "app.log" && p.around === "15")).toBe(true);
      await waitFor(() => expect(scrollSpy).toHaveBeenCalled());

      fireEvent.input(input, { target: { value: "second" } });
      await waitFor(() => {
        const pre = document.querySelector('[data-testid="preview-content"]');
        if (!pre || !pre.textContent?.includes("second line only")) {
          throw new Error("new match window not rendered");
        }
      }, { timeout: 2000 });
      await waitForLineNumber(3);
      expect(document.body.textContent).not.toContain("first needle here");
      expect(calls.preview.some((p) => p.path === "app.log" && p.around === "30")).toBe(true);
    } finally {
      if (originalScroll === undefined) {
        delete (HTMLElement.prototype as unknown as { scrollIntoView?: unknown }).scrollIntoView;
      } else {
        (HTMLElement.prototype as unknown as { scrollIntoView: unknown }).scrollIntoView = originalScroll;
      }
    }
  });

  it("reuses the loaded window when navigating between matches inside it", async () => {
    const calls = installFetch();
    const scrollSpy = vi.fn();
    const originalScroll = (HTMLElement.prototype as unknown as { scrollIntoView?: unknown }).scrollIntoView;
    (HTMLElement.prototype as unknown as { scrollIntoView: unknown }).scrollIntoView = scrollSpy;
    try {
      renderPage();
      await selectAppLog();
      const input = screen.getByLabelText("search log lines") as HTMLInputElement;
      fireEvent.input(input, { target: { value: "same" } });
      await waitFor(() => {
        const pre = document.querySelector('[data-testid="preview-content"]');
        if (!pre || !pre.textContent?.includes("same keyword one") || !pre.textContent?.includes("same keyword two")) {
          throw new Error("shared match window not rendered");
        }
      }, { timeout: 2000 });
      await waitForLineNumber(2);
      const pre = document.querySelector('[data-testid="preview-content"]') as HTMLElement;
      const aroundCalls = () => calls.preview.filter((p) => p.around !== null).length;
      expect(aroundCalls()).toBe(1);
      const marks = () => Array.from(pre.querySelectorAll("mark"));
      const currentMark = () => pre.querySelector("mark.current-match");
      expect(marks().indexOf(currentMark() as HTMLElement)).toBe(0);
      await waitFor(() => expect(scrollSpy).toHaveBeenCalled());

      fireEvent.click(screen.getByLabelText("next match"));
      await waitForLineNumber(3);
      expect(aroundCalls()).toBe(1);
      expect(document.querySelector('[data-testid="preview-content"]')).toBe(pre);
      expect(marks().indexOf(currentMark() as HTMLElement)).toBe(1);
      expect(screen.queryByText("loading match…")).toBeNull();
      await waitFor(() => expect(scrollSpy.mock.calls.length).toBeGreaterThanOrEqual(2));

      fireEvent.click(screen.getByLabelText("previous match"));
      await waitForLineNumber(2);
      expect(aroundCalls()).toBe(1);
      expect(marks().indexOf(currentMark() as HTMLElement)).toBe(0);
    } finally {
      if (originalScroll === undefined) {
        delete (HTMLElement.prototype as unknown as { scrollIntoView?: unknown }).scrollIntoView;
      } else {
        (HTMLElement.prototype as unknown as { scrollIntoView: unknown }).scrollIntoView = originalScroll;
      }
    }
  });

  it("toggles filter mode for the active query", async () => {
    installFetch();
    renderPage();
    await selectAppLog();
    const input = screen.getByLabelText("search log lines") as HTMLInputElement;
    const filter = screen.getByLabelText("filter") as HTMLInputElement;
    fireEvent.input(input, { target: { value: "needle" } });
    await waitForLineNumber(2);

    fireEvent.click(filter);
    await waitFor(() => {
      const results = document.querySelector('[data-testid="log-search-results"]');
      if (!results || !results.textContent?.includes("first needle here")) {
        throw new Error("filtered view not rendered");
      }
    }, { timeout: 2000 });
    expect(document.querySelector('[data-testid="preview-content"]')).toBeNull();
    expect(document.querySelectorAll('[data-testid="log-search-results"] mark')).toHaveLength(2);
    expect(screen.queryByTestId("match-line-number")).toBeNull();

    fireEvent.click(filter);
    await waitFor(() => {
      const pre = document.querySelector('[data-testid="preview-content"]');
      if (!pre || !pre.textContent?.includes("first needle here")) {
        throw new Error("unfiltered view not restored");
      }
    }, { timeout: 2000 });
    expect(document.querySelector('[data-testid="log-search-results"]')).toBeNull();
    await waitForLineNumber(2);
  });

  it("enables navigation only with matches, pages forward and wraps at file boundaries", async () => {
    const calls = installFetch();
    renderPage();
    await selectAppLog();
    const input = screen.getByLabelText("search log lines") as HTMLInputElement;
    const prev = screen.getByLabelText("previous match") as HTMLButtonElement;
    const next = screen.getByLabelText("next match") as HTMLButtonElement;
    const backwards = screen.getByLabelText("backwards") as HTMLButtonElement;
    expect(prev.disabled).toBe(true);
    expect(next.disabled).toBe(true);
    expect(backwards.disabled).toBe(true);

    fireEvent.input(input, { target: { value: "zzz" } });
    await screen.findByTestId("search-no-matches", {}, { timeout: 2000 });
    expect(prev.disabled).toBe(true);
    expect(next.disabled).toBe(true);

    fireEvent.input(input, { target: { value: "needle" } });
    await waitForLineNumber(2);
    await waitFor(() => {
      expect((screen.getByLabelText("next match") as HTMLButtonElement).disabled).toBe(false);
    });

    fireEvent.click(screen.getByLabelText("next match"));
    await waitForLineNumber(5);
    await waitFor(() => {
      const pre = document.querySelector('[data-testid="preview-content"]');
      if (!pre || !pre.textContent?.includes("another Needle")) throw new Error("outside match window not fetched");
    });
    expect(calls.preview.some((p) => p.path === "app.log" && p.around === "200")).toBe(true);
    await waitFor(() => {
      expect((screen.getByLabelText("next match") as HTMLButtonElement).disabled).toBe(false);
    });
    fireEvent.click(screen.getByLabelText("next match"));
    await waitForLineNumber(9);
    expect(calls.search.some((c) => c.q === "needle" && c.cursor === "p2" && c.direction === "forward")).toBe(true);
    await waitFor(() => {
      expect((screen.getByLabelText("next match") as HTMLButtonElement).disabled).toBe(false);
    });
    fireEvent.click(screen.getByLabelText("next match"));
    await waitForLineNumber(2);
    fireEvent.click(screen.getByLabelText("previous match"));
    await waitForLineNumber(9);
  });

  it("wraps previous from the first match and backwards reverses search direction", async () => {
    const calls = installFetch();
    renderPage();
    await selectAppLog();
    const input = screen.getByLabelText("search log lines") as HTMLInputElement;
    fireEvent.input(input, { target: { value: "needle" } });
    await waitForLineNumber(2);
    await waitFor(() => {
      expect((screen.getByLabelText("previous match") as HTMLButtonElement).disabled).toBe(false);
    });

    fireEvent.click(screen.getByLabelText("previous match"));
    await waitForLineNumber(9);
    expect(calls.search.some((c) => c.q === "needle" && c.direction === "backward" && !c.cursor)).toBe(true);
    fireEvent.click(screen.getByLabelText("next match"));
    await waitForLineNumber(2);

    const backwards = screen.getByLabelText("backwards") as HTMLButtonElement;
    fireEvent.click(backwards);
    await waitForLineNumber(9);
    expect(backwards.getAttribute("aria-pressed")).toBe("true");
    await waitFor(() => {
      expect((screen.getByLabelText("next match") as HTMLButtonElement).disabled).toBe(false);
    });
    fireEvent.click(screen.getByLabelText("next match"));
    await waitForLineNumber(5);
    fireEvent.click(screen.getByLabelText("previous match"));
    await waitForLineNumber(9);
  });

  it("clears unfiltered navigation state with the inline × button", async () => {
    installFetch();
    renderPage();
    await selectAppLog();
    const input = screen.getByLabelText("search log lines") as HTMLInputElement;
    fireEvent.input(input, { target: { value: "needle" } });
    await waitForLineNumber(2);
    await waitFor(() => {
      expect((screen.getByLabelText("backwards") as HTMLButtonElement).disabled).toBe(false);
    });
    fireEvent.click(screen.getByLabelText("backwards"));
    await waitForLineNumber(9);
    const backwards = screen.getByLabelText("backwards") as HTMLButtonElement;

    fireEvent.click(screen.getByLabelText("clear search"));
    expect(input.value).toBe("");
    expect(screen.queryByLabelText("clear search")).toBeNull();
    expect(screen.queryByTestId("match-line-number")).toBeNull();
    expect(backwards.getAttribute("aria-pressed")).toBe("false");
    expect(backwards.disabled).toBe(true);
    expect(document.querySelector("mark.current-match")).toBeNull();
    await waitFor(() => {
      const pre = document.querySelector('[data-testid="preview-content"]');
      if (!pre || pre.textContent !== "cdefghij") throw new Error("ordinary preview not restored");
    });
  });

  it("ignores stale search responses after a newer query", async () => {
    const calls = installFetch();
    renderPage();
    await selectAppLog();
    const input = screen.getByLabelText("search log lines") as HTMLInputElement;
    fireEvent.input(input, { target: { value: "slow" } });
    await waitFor(() => {
      expect(calls.search.some((c) => c.q === "slow")).toBe(true);
    }, { timeout: 2000 });
    fireEvent.input(input, { target: { value: "needle" } });
    await waitForLineNumber(2);
    await new Promise((resolve) => setTimeout(resolve, 250));
    await waitForLineNumber(2);
    expect(screen.getByTestId("match-line-number").textContent).not.toContain("line 7");
    expect(document.querySelector('[data-testid="preview-content"]')?.textContent).toContain("first needle here");
  });
});
