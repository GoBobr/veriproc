import { describe, it, expect } from "vitest";
import { readFileSync } from "node:fs";

const styles = readFileSync("src/styles.css", "utf8");

function cssBlock(selector: string): string {
  const start = styles.indexOf(`${selector} {`);
  if (start < 0) return "";
  const end = styles.indexOf("}", start);
  return end < 0 ? "" : styles.slice(start, end + 1);
}

describe("dashboard instance card layout", () => {
  it("aligns cards left with 10px outer and inter-card spacing", () => {
    const grid = cssBlock(".grid");
    expect(grid).toMatch(/gap:\s*10px/);
    expect(grid).toMatch(/padding:\s*10px/);
    expect(grid).toMatch(/justify-items:\s*start/);

    const card = cssBlock(".instance-block");
    expect(card).toMatch(/justify-self:\s*start/);
    expect(card).not.toMatch(/justify-self:\s*center/);
    expect(card).toMatch(/margin:\s*0/);
  });
});
