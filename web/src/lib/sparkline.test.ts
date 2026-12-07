import { describe, expect, it } from "vitest";
import { SPARK_HALO_R, buildNetworkSpark } from "./sparkline";

describe("buildNetworkSpark", () => {
  it.each([
    { label: "standard 90px", width: 238, height: 90 },
    { label: "compact 74px (max-height: 860px)", width: 240, height: 74 },
    { label: "ultra-compact 60px (max-height: 766px)", width: 240, height: 60 },
    { label: "medium column 222px", width: 222, height: 74 },
    { label: "mobile drawer 268px", width: 268, height: 90 },
  ])("keeps baseline, curves, and endpoint halos strictly inside $label container", ({ width, height }) => {
    const rx = [2200, 1800, 2170, 2170, 2170, 2170];
    const tx = [790 * 1024, 120 * 1024, 34.4 * 1024, 34.4 * 1024, 34.4 * 1024, 34.4 * 1024];

    const spark = buildNetworkSpark({ rx, tx, maxSlots: 20, width, height });

    expect(spark.base + SPARK_HALO_R.rx).toBeLessThanOrEqual(height);
    expect(spark.top).toBeGreaterThan(0);
    expect(spark.mid).toBeGreaterThan(spark.top);
    expect(spark.mid).toBeLessThan(spark.base);
    expect(spark.right + SPARK_HALO_R.rx).toBeLessThanOrEqual(width);

    expect(spark.rx.dot).not.toBeNull();
    expect(spark.tx.dot).not.toBeNull();
    expect(spark.rx.dot!.y).toBeLessThanOrEqual(spark.base);
    expect(spark.rx.dot!.y).toBeGreaterThanOrEqual(spark.top);
    expect(spark.tx.dot!.y).toBeLessThanOrEqual(spark.base);
    expect(spark.tx.dot!.y).toBeGreaterThanOrEqual(spark.top);
    expect(spark.tx.dot!.y + SPARK_HALO_R.tx).toBeLessThanOrEqual(height);
  });

  it("shows the dominant series dot when rx and tx endpoints overlap", () => {
    const spark = buildNetworkSpark({
      rx: [5000, 2170],
      tx: [790 * 1024, 34.4 * 1024],
      maxSlots: 20,
      width: 240,
      height: 74,
    });
    expect(spark.showTxDot).toBe(true);
    expect(spark.showRxDot).toBe(false);
  });

  it("shows both dots when rx and tx endpoints are vertically separated", () => {
    const spark = buildNetworkSpark({
      rx: [100 * 1024, 400 * 1024],
      tx: [100 * 1024, 10 * 1024],
      maxSlots: 20,
      width: 240,
      height: 90,
    });
    expect(spark.showRxDot).toBe(true);
    expect(spark.showTxDot).toBe(true);
  });

  it("handles empty and single-sample histories safely", () => {
    const empty = buildNetworkSpark({ rx: [], tx: [], maxSlots: 20, width: 238, height: 74 });
    expect(empty.rx.dot).toBeNull();
    expect(empty.rx.active).toBe(false);
    expect(empty.showRxDot).toBe(false);

    const single = buildNetworkSpark({ rx: [12000], tx: [0], maxSlots: 20, width: 238, height: 74 });
    expect(single.rx.dot).not.toBeNull();
    expect(single.showRxDot).toBe(true);
    expect(single.showTxDot).toBe(false);
  });
});
