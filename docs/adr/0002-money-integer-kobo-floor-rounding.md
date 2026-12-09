# Money is integer minor units; percentage rules round down

All amounts are stored and computed as integer minor units (kobo) with an explicit currency code; no floating-point money is allowed. Percentage allocations are floored to the kobo before the available-funds check, so the sum of percentage rules can never exceed the Salary Payment. The leftover kobo stays in the Salary Account. We chose floor over half-up because half-up can make two 50% rules exceed the salary by one kobo and force a rule to be skipped for a rounding artefact.
