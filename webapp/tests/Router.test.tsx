import { describe, it, expect, afterEach } from "vitest";
import { render, screen, cleanup } from "@testing-library/preact";
import { useRoute, stationSelectionHref } from "../src/state/router";

function RouteProbe() {
  const route = useRoute();
  const selection = route.stationSelection;
  const selectionText = !selection
    ? ""
    : selection.mode === "stations"
      ? selection.stationIDs.join(",")
      : selection.mode;
  return (
    <div data-testid="route">
      {route.page}|{route.instanceID ?? ""}|{route.stationID ?? ""}|{selectionText}
    </div>
  );
}

function renderRoute(hash: string): string {
  location.hash = hash;
  render(<RouteProbe />);
  return screen.getByTestId("route").textContent ?? "";
}

afterEach(() => {
  cleanup();
  location.hash = "";
});

describe("hash router station selection", () => {
  it("defaults a pathless station route to all stations", () => {
    expect(renderRoute("#/instances/i1/stations")).toBe("station|i1||all");
  });

  it("keeps a legacy station path as the single selected station", () => {
    expect(renderRoute("#/instances/i1/stations/watch")).toBe("station|i1|watch|watch");
  });

  it("parses explicit none and all modes", () => {
    expect(renderRoute("#/instances/i1/stations?mode=none")).toBe("station|i1||none");
    cleanup();
    expect(renderRoute("#/instances/i1/stations?mode=all")).toBe("station|i1||all");
  });

  it("parses repeated stations values and prefers them over the path station", () => {
    expect(renderRoute("#/instances/i1/stations?stations=watch&stations=s_ndv")).toBe(
      "station|i1||watch,s_ndv"
    );
    cleanup();
    expect(renderRoute("#/instances/i1/stations/watch?stations=s_ndv")).toBe(
      "station|i1|watch|s_ndv"
    );
  });

  it("encodes station selections into canonical hash URLs", () => {
    expect(stationSelectionHref("i1", { mode: "all" })).toBe("#/instances/i1/stations?mode=all");
    expect(stationSelectionHref("i1", { mode: "none" })).toBe("#/instances/i1/stations?mode=none");
    expect(
      stationSelectionHref("i1", { mode: "stations", stationIDs: ["watch"] })
    ).toBe("#/instances/i1/stations/watch");
    expect(
      stationSelectionHref("i1", { mode: "stations", stationIDs: ["watch", "s_ndv"] })
    ).toBe("#/instances/i1/stations?stations=watch&stations=s_ndv");
  });
});
