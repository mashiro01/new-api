# Public coding/agent routing holdout sources

Date checked: 2026-08-13

## Scope

The routing holdout uses public task descriptions to test task-to-model-tier
classification. It does not use gold patches, tests, reference solutions, or
benchmark scores, and it does not measure whether a model can solve the task.

The task-class labels and acceptable model sets are new-api policy judgments;
they are not labels supplied by SWE-bench or Terminal-Bench.

## Primary sources

- [SWE-bench evaluation guide](https://github.com/SWE-bench/SWE-bench/blob/main/docs/guides/evaluation.md)
  documents that instances originate from real GitHub issues and are evaluated
  by applying a submitted patch and running repository tests.
- [SWE-bench Verified](https://huggingface.co/datasets/princeton-nlp/SWE-bench_Verified)
  is the official 500-instance human-validated subset. Holdout records pin its
  dataset revision `c104f840cc67f8b6eec6f759ebc8b2693d585d4a` in their source IDs.
- [Terminal-Bench task repository](https://github.com/harbor-framework/terminal-bench/tree/d435a67e30ecb41f916716607c30c4646f208ee6/tasks)
  contains reproducible terminal-agent tasks with instructions, environments,
  and verifiers. Every selected link is pinned to commit
  `d435a67e30ecb41f916716607c30c4646f208ee6`.

## Selection rules

The frozen holdout covers:

- short local edits that should avoid unnecessary escalation;
- ordinary feature and regression work;
- repository-scale diagnosis, migration, security, performance, and stateful
  agent work;
- theorem proving and formal algorithmic reasoning;
- deceptively short incident descriptions whose unknown root cause requires a
  stronger diagnosis tier.

Only a paraphrased task description is sent to the classifier. Public source
identity is retained in evaluation output for auditability but is not included
in the classifier request. The holdout is frozen before its first run and must
not be used to tune `config.shadow.yaml`; any later policy change requires a new
holdout version.
