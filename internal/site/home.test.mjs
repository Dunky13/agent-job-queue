import assert from "node:assert/strict";
import test from "node:test";
import { JOBS, loadAt, schedule } from "../../site/home.js";

const peak = (jobs) => Math.max(...jobs.map((job) => loadAt(jobs, job.s)));

test("everyone at once starts every job when it asks", () => {
  const jobs = schedule("all", 1);
  assert.equal(peak(jobs), 4);
  assert.ok(jobs.every((job) => job.s === job.d));
});

for (const limit of [1, 2, 3, 4]) {
  test(`taking turns respects a parallel limit of ${limit}`, () => {
    const jobs = schedule("turns", limit);
    assert.equal(jobs.length, JOBS.length);
    assert.ok(peak(jobs) <= limit);
    jobs.forEach((job, i) => {
      assert.ok(job.s >= job.d);
      assert.equal(job.e - job.s, JOBS[i][3]);
      assert.ok(job.e <= 120, "the job ends inside the chart");
    });
    const starts = [...jobs].sort((a, b) => a.d - b.d).map((job) => job.s);
    assert.deepEqual(starts, [...starts].sort((a, b) => a - b), "jobs start in the order they asked");
  });
}
