// Same focused gate for both Windows build workflows. These are fixture-based
// tests: no agy login, live model calls, or changes to a user's configuration.
const { spawnSync } = require('node:child_process');
const path = require('node:path');

const cwd = path.resolve(__dirname, '..');
function run(command, args) {
  const result = spawnSync(command, args, { cwd, stdio: 'inherit', shell: false });
  if (result.error) throw result.error;
  if (result.status !== 0) process.exit(result.status ?? 1);
}

run(process.execPath, ['--require', './scripts/test-network-guard.cjs', '--test',
  'scripts/conversations-regression.test.cjs',
  'scripts/conversation-models-regression.test.cjs',
  'scripts/workbench-regression.test.cjs',
  'scripts/antigravity-quota.test.cjs',
  'scripts/antigravity-headless.test.cjs',
  'scripts/cross-platform-copy.test.cjs',
  'scripts/desktop-focus.test.cjs',
]);

const go = (pkg, testNames) => run('go', [
  'test', '-count=1', '-v', '-timeout=2m', '-run', testNames, pkg,
]);
go('./internal/api', '^Test(ConversationModelAPIIsScopedValidatedAndRevisionChecked|CRLFCheckoutDiffsLikeGit|DiffRespectsPathLineEndingAttributes|AntigravityQuotaEndpoint|AntigravityRefreshQuotaIsBestEffortAndNotForced|AntigravityQuotaCleanupConflict|WindowsPublishCheckpointPreservesReadOnlyFile|WindowsFileInUseIsReported)$');
go('./internal/engine', '^Test(SlotScheduler|ConversationModelExecutionUsesTaskSnapshotNotLatestOverride$)');

if (process.platform === 'win32') {
  go('./internal/acp', '^Test(QuotaLateResult|QuotaSignOut|AccountProbeCache|NativeQuotaNeverLaunches|WindowsSSH|SSHWindowsBase|SSHRuntimeEligibility$|SSHRunGuard|SSHWorkspaceRelay|SSHGuard|SSHGateNever|ManagedSSH|CoordinatorSSH|WindowsLocalAccountConsentAndIsolationGuard$|WindowsHeadlessResolutionAndSandbox$|HeadlessRuntimeRejectsDependenciesInResolvedWorkspace$|ACPSessionFilesCreatesPrivateHistoryBeforeMarker$|WindowsIsolation|WindowsAccount|WindowsBridge.*Cleanup|WindowsInstall|WindowsRotationNeverUsesLocalAccount$|WindowsQuotaIsolationRequiresLiveLeaseAndPrivateTemp$|WindowsNativeQuotaProfilesKeepAccountsAndLegacySeparate$|WindowsOrdinaryBuildKeepsLegacyNewAccountLayout$|PinnedWindowsPreviewZIP$)');
}
