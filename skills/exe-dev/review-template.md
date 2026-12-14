# Independent review

Give the reviewer the base and head commits, the PR's intended change, the affected behavior, and any relevant repository guidance. Start from a clean, isolated checkout at that head with only the necessary access. Never connect review tests to production or shared state.

Review the diff for correctness, regressions, security, privacy and missing verification. Cite the affected file and line for each actionable finding, explain who is affected and when, and distinguish observed behavior from inference. Report what was tested and any limitations. The reviewer does not edit or merge the PR.

Send findings to the owning worker. Fix valid findings or respond with evidence; review the new head after any change and clean up the review's own resources.
