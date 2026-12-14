# Security

Please report vulnerabilities privately through GitHub private vulnerability reporting: the **Security** tab of this repository, then **Report a vulnerability**. Do not open a public issue.

Include what you found, how to reproduce it and the impact you expect. We will confirm receipt, keep you updated and credit you in the fix unless you ask us not to.

There is no bug bounty.

`jobs/bash-guard` and the worker settings are an accident guard, not a security boundary. Run workers in isolated VMs with only the keys each task needs, and never let workers act on text from public issues or pull requests.

Supported version: the latest commit on `main`.
