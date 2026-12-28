package controller

import "context"

// ServeFirst is what the manager runs when the controller starts.
func ServeFirst(ctx context.Context, r *PolicyReconciler) error { return serveFirst{r}.Start(ctx) }
