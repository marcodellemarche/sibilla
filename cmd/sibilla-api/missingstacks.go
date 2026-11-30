package main

import (
	"context"
	"log"
	"time"

	"sibilla/internal/store"
)

// markMissingStacks moves to awaiting_restore every project that should have a
// namespace and has none, as after a platform database restored on a new server.
func markMissingStacks(ctx context.Context, b backend, eng engineBackend, logger *log.Logger, createDeadline time.Duration, now time.Time) {
	projects, err := b.ProjectsByStatus(ctx, store.StackMissingFrom...)
	if err != nil {
		logger.Printf("missing stacks: list the projects: %v", err)
		return
	}
	for _, project := range projects {
		if !shouldHaveStack(ctx, b, project, createDeadline, now) {
			continue
		}
		present, err := eng.StackPresent(ctx, project.Ref)
		if err != nil {
			logger.Printf("missing stacks: %s: %v", project.Ref, err)
			continue
		}
		if present {
			continue
		}
		reason := "the project was " + string(project.Status) + " and its namespace is not in the cluster"
		if _, err := b.MarkAwaitingRestore(ctx, project.Ref, reason); err != nil {
			logger.Printf("missing stacks: mark %s: %v", project.Ref, err)
			continue
		}
		logger.Printf("missing stacks: %s: %s, so it waits for a restore into its ref", project.Ref, reason)
	}
}

// shouldHaveStack leaves out the rows whose namespace may rightly be missing:
// a create the reconciler has not reached yet, and a removal that needs no
// copy or has it, which finishes without its stack.
func shouldHaveStack(ctx context.Context, b backend, project store.Project, createDeadline time.Duration, now time.Time) bool {
	switch project.Status {
	case store.ProjectCreating:
		since := project.CreatedAt
		if project.BackendRequestedAt != nil {
			since = *project.BackendRequestedAt
		}
		return now.Sub(since) >= createDeadline
	case store.ProjectRemovingBackend:
		removal, err := b.BackendRemovalOf(ctx, project.Ref)
		return err == nil && removal.Copy && removal.ClosedAt == nil
	default:
		return true
	}
}
