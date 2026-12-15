package rawtree

// Keep the original phase constants available to callers. The generator now
// prefixes them because both the phase and the severity contain "error".
const (
	Degraded          = ClusterLifecyclePhaseDegraded
	Error             = ClusterLifecyclePhaseError
	Pausing           = ClusterLifecyclePhasePausing
	Provisioning      = ClusterLifecyclePhaseProvisioning
	Ready             = ClusterLifecyclePhaseReady
	ReadyWithFailures = ClusterLifecyclePhaseReadyWithFailures
	Reconciling       = ClusterLifecyclePhaseReconciling
	Resuming          = ClusterLifecyclePhaseResuming
	RollingKeeper     = ClusterLifecyclePhaseRollingKeeper
	RollingRawtree    = ClusterLifecyclePhaseRollingRawtree
	Routing           = ClusterLifecyclePhaseRouting
	Stopped           = ClusterLifecyclePhaseStopped
	SyncingReplica    = ClusterLifecyclePhaseSyncingReplica
	Terminating       = ClusterLifecyclePhaseTerminating
	Unknown           = ClusterLifecyclePhaseUnknown
	UpdateAvailable   = ClusterLifecyclePhaseUpdateAvailable
	Upgrading         = ClusterLifecyclePhaseUpgrading
)
