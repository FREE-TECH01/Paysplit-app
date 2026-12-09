# A Split Execution is scoped to one Salary Payment

Automatic execution creates one Split Execution per confirmed Salary Payment. Manual Run Now selects the oldest Salary Payment with unallocated funds and creates a separate execution against it; it excludes rules that already have a successful or pending allocation for that payment and may re-run rules that were skipped or failed. This keeps the percentage base unambiguous, makes duplicate prevention a unique constraint on the automatic execution, and prevents Run Now from pooling salary across payments.
