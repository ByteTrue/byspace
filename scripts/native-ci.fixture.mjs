// Synthetic ARM execution in the step positions of the reviewed #501 workflow.
export const workflow = {
  path: ".github/workflows/ci.yml",
  type: "file",
  sha: "44b921d54befba92e8009d435da7169462fe616b",
};

export function nativeExecution(jobs) {
  const mac = jobs.find((job) => job.name === "go-tests (macOS)");
  mac.labels = ["macos-15"];
  const names = [
    "Set up job",
    "Verify Apple Silicon runner",
    "Run actions/checkout",
    "Run actions/setup-go",
    "Test native tray",
    "Test process identity and daemon handoff",
    "Test file observation",
    "Test checkout observation",
  ];
  const start = Date.parse(mac.started_at);
  mac.steps = names.map((name, index) => {
    const number = index + 1;
    const started_at = new Date(start + index * 1000).toISOString();
    const completed_at = new Date(start + number * 1000).toISOString();
    return { name, number, status: "completed", conclusion: "success", started_at, completed_at };
  });
  return mac;
}
