# Dense timeline browser measurements

Reference profile: Linux x86-64 on AMD EPYC 9V45, Node 24.22.3, headless
Chromium 158.0.8127.0, 1440 × 900 viewport. The fixture injects 30 projects,
300 milestones and 500 edges into the production frontend. Adjacent pairs of
milestones share a date, and approximately three quarters of edges are
required dependencies.

After building the frontend and backend, run the browser harness against a
disposable database. Set the optional browser path for the reference runtime.

```sh
ROADMAP_ENFORCE_DENSE_BUDGET=1 \
ROADMAP_TEST_BROWSER_EXECUTABLE=/path/to/chromium \
bash scripts/test-browser.sh dense.spec.ts
```

The test dispatches each input 16 times. It samples elapsed time to the second
animation-frame callback and checks that the expected DOM change occurred. The
result estimates input-to-presentation latency, including frame scheduling.
Shared CI checks graph behavior and reports the measurements. The opt-in
reference run enforces the 100 ms p95 budget for hover and filtering.

| Interaction | Baseline p95 (ms) | Updated p95 (ms, two runs) |
| --- | ---: | ---: |
| Hover and dependency highlight | 139.6 | 57.6–93.7 |
| Filter projects by matching milestone text | 53.2 | 46.6–47.8 |
| Fit zoom mode | 131.1 | 86.9–115.9 |
| Zoom from Fit to year | 87.8 | 73.8–98.4 |

Baseline used the frontend at commit `837bc94`. Updated runs show the range of
two observed p95 values, since browser timings vary with host load. Both
updated runs met the hover and filter budgets. The fixture also asserts that
all edges remain in the DOM and that two distinct markers on the same date
can be selected with the keyboard.
