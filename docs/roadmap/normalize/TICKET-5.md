# Investigate and raise context-budget cap

**Type:** `wayfinder:research`
**Map:** [MAP.md](MAP.md)
**Status:** closed (deferred to v2)

## Question

The current `ContextBudget` caps at 20 items / 40,000 characters per normalization batch. With Deepseek V3 (Flash/equivalent) supporting a 1M-token context window, this cap appears extremely conservative. What cap is actually appropriate, and what risk does raising it carry?

Investigate:
1. What is the actual token-to-char ratio for Russian job post text? (Estimate batch token count at current cap.)
2. What does the provider rate-limit at — is there a per-request token limit lower than the model's context window?
3. What is the structured-output reliability at higher item counts — does JSON parsing error rate increase with batch size?
4. What is the safe upper bound for items-per-batch given the above?
5. Is the 40k-char cap in `agent/batch.py` the right lever, or is the 20-item cap the binding constraint?

## Answer

This ticket has been explicitly deferred to v2 by user request to focus on the `responsibilities` description field changes first and evaluate the reduced load.

