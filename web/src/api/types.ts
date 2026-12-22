export interface VersionSchemas {
  /** The apiVersion of a scenario manifest (urumi.yaml, kind: Scenario). */
  scenario: string;
  catalog: string;
  report: string;
}

export interface DriverMetadata {
  name: string;
  version: string;
  builtin: boolean;
  description?: string;
}

/** Whether this computer runs pack commands in the sandbox: on, turned off with URUMI_SANDBOX=off, or unable to run. */
export type SandboxState = 'on' | 'off' | 'unavailable';

export interface SandboxStatus {
  state: SandboxState;
  /** Why the sandbox can't run here, when it is unavailable. */
  reason?: string;
}

export interface VersionInfo {
  version: string;
  commit: string;
  buildDate: string;
  goVersion: string;
  platform: string;
  pluginProtocol: string;
  schemas: VersionSchemas;
  drivers: DriverMetadata[];
  sandbox?: SandboxStatus;
}

export interface PackAuthor {
  name: string;
  url?: string;
}

export interface PackReference {
  title: string;
  url: string;
}

export interface DomainInfo {
  id: string;
  title: string;
}

export interface StrictModeSettings {
  enabled: boolean;
  allowPause?: boolean;
  maxBreaks?: number;
  maxBreakDuration?: string;
}

export interface PracticeModeSettings {
  enabled: boolean;
  allowLiveCheck?: boolean;
  allowHints?: boolean;
  allowKeepAliveOnFinish?: boolean;
}

export interface PackSettings {
  duration: string;
  passingScore: number;
  modes?: {
    strict?: StrictModeSettings;
    practice?: PracticeModeSettings;
  };
  preflight?: {
    costWarning?: string;
    envVars?: string[];
  };
}

export interface ProfileBrief {
  driver: string;
  targetIds: string[];
  costWarning?: string;
  /** What the scenario does on this computer with this profile, and how contained it is. */
  review?: HostReview;
}

/** A pack Urumi knows about but could not load. */
export interface PackProblem {
  /** The installed pack's ID; empty for a folder found with --pack-dir. */
  id?: string;
  title?: string;
  path: string;
  sourceType: string;
  /** Whether Remove and Update work on this pack. */
  installed: boolean;
  reason: string;
}

export interface PackSummary {
  /** The scenario's ID. It is unique within its pack. */
  id: string;
  title: string;
  version: string;
  /** The pack the scenario belongs to. A scenario that is its own pack has its own ID here. */
  packId?: string;
  packTitle?: string;
  packVersion?: string;
  minAppVersion?: string;
  difficulty?: string;
  authors?: PackAuthor[];
  license?: string;
  tags?: string[];
  summary?: string;
  rules?: string[];
  references?: PackReference[];
  settings: PackSettings;
  domains: DomainInfo[];
  domainWeights?: Record<string, number>;
  defaultProfile: string;
  profiles: Record<string, ProfileBrief>;
  questionCount: number;
  path: string;
  sourceType: string;
  /** Why the scenario can't be started yet: it is locked in every collection that lists it. */
  lockedReason?: string;
  /** True when this scenario is hidden in the Library (individually or because its whole pack is hidden). */
  hidden?: boolean;
  /** True when the whole pack containing this scenario is hidden in the Library. */
  packHidden?: boolean;
}

export type CollectionStepState = 'locked' | 'open' | 'done' | 'passed';

export interface CollectionStep {
  scenarioId: string;
  title: string;
  state: CollectionStepState;
  /** Why a locked step is locked. */
  reason?: string;
  waiting?: string[];
  best?: { passed: boolean; percentage: number };
  /** The step's scenario isn't in the pack, so it can't be started. */
  missing?: boolean;
}

/** Scenarios of one pack in an order, with the person's progress through them. */
export interface CollectionSummary {
  id: string;
  packId: string;
  packTitle?: string;
  title: string;
  version: string;
  difficulty?: string;
  summary?: string;
  tags?: string[];
  progression: { unlock?: 'none' | 'sequential'; requirePass?: boolean; countModes?: SessionMode[] };
  steps: CollectionStep[];
  passed: number;
  total: number;
  path: string;
}

export interface ToolDownload {
  name: string;
  version: string;
  host: string;
  size: number;
}

export interface PreflightCheck {
  name: string;
  ok: boolean;
  warning?: boolean;
  message?: string;
  fixHint?: string;
  // Set when Urumi downloads this tool at Start instead of using an installed copy.
  download?: ToolDownload;
}

export interface PreflightReport {
  ready: boolean;
  profile: string;
  checks: PreflightCheck[];
}

export type SessionState =
  | 'preflight'
  | 'provisioning'
  | 'active'
  | 'paused'
  | 'grading'
  | 'cleaning_up'
  | 'kept'
  | 'completed'
  | 'abandoned'
  | 'orphaned'
  | 'failed';

export type SessionMode = 'strict' | 'practice';

export interface ReportSummary {
  schemaVersion?: string;
  passed: boolean;
  incomplete?: boolean;
  errorCount?: number;
  score: number;
  maxScore: number;
  percentage: number;
  createdAt?: string;
}

/** A scenario found in a subfolder of a source. */
export interface FoundPack {
  subpath: string;
  /** A pack is added whole, with its scenarios. A scenario outside a pack is its own pack. */
  kind?: 'Pack' | 'Scenario';
  /** How many scenarios a pack holds. */
  scenarios?: number;
  id?: string;
  title?: string;
  version?: string;
  installed?: boolean;
  /** Why this scenario can't be added. */
  problem?: string;
}

export interface SessionRecord {
  id: string;
  packId: string;
  packVersion: string;
  /** The scenario in the pack. Older sessions don't have it, and their scenario is the pack. */
  scenarioId?: string;
  scenarioVersion?: string;
  packDir: string;
  profile: string;
  driver: string;
  mode: SessionMode;
  state: SessionState;
  durationSeconds: number;
  /** Negative once a practice run goes over its duration. */
  remainingSeconds: number;
  breaksUsed: number;
  maxBreaks: number;
  breakRemainingSeconds: number;
  errorMessage?: string;
  startedAt?: string;
  finishedAt?: string;
  createdAt: string;
  updatedAt: string;
  report?: ReportSummary;
  /** No process runs this session any more, but its lab may still exist. */
  interrupted?: boolean;
  /** This run of Urumi is building or running the session, and a page can go back to it. */
  running?: boolean;
}

export interface AnswerRecord {
  sessionId: string;
  questionId: string;
  selected: string[];
  textAnswer: string;
  flagged: boolean;
  notes: string;
  steps: boolean[];
  timeSpentSeconds: number;
  updatedAt: string;
}

export interface TargetEndpoint {
  id: string;
  label: string;
  default?: boolean;
  host: string;
  publicHost?: string;
  ports?: Record<string, number>;
  urls?: Record<string, string>;
  metadata?: Record<string, unknown>;
  transport: {
    type: string;
    service?: string;
    host?: string;
    user?: string;
    port?: number;
    path?: string;
    shell?: string[];
    workdir?: string;
  };
  capabilities: {
    terminal?: boolean;
    webTab?: boolean;
    editor?: {
      enabled: boolean;
      rootPath?: string;
    };
  };
}

export interface QuestionOption {
  id: string;
  text: string;
}

export interface RenderedQuestion {
  id: string;
  type: 'lab' | 'single_choice' | 'multi_choice' | 'short_answer' | string;
  domain: string;
  title: string;
  weight: number;
  target?: string;
  connectionHint?: string;
  promptMarkdown: string;
  /** The prompt file's folder in the pack. Pictures in the prompt are relative to it. */
  promptDir?: string;
  hints?: string[];
  steps?: string[];
  options?: QuestionOption[];
}

export interface RenderedScenario {
  topologyMarkdown?: string;
  /** The Lab Brief's folder in the pack. Pictures in it are relative to it. */
  topologyDir?: string;
  questions: RenderedQuestion[];
}

export interface SessionProcessRecord {
  sessionId: string;
  name: string;
  role: string;
  pid: number;
  pgid: number;
  startTime: string;
  command?: string;
  logPath?: string;
  state: string;
  exitCode?: number | null;
  errorMessage?: string;
  createdAt: string;
  updatedAt: string;
}

export interface ProcessExitEvent {
  name: string;
  exitCode?: number | null;
  error?: string;
  logTail?: string[];
}

export interface SessionDetailResponse {
  session: SessionRecord;
  answers: AnswerRecord[];
  topology: {
    targets?: TargetEndpoint[] | Record<string, TargetEndpoint> | null;
    outputs?: Record<string, unknown>;
  };
  rendered?: RenderedScenario;
  processes?: SessionProcessRecord[];
  pack?: {
    title: string;
    passingScore: number;
    domains: DomainInfo[];
    settings: PackSettings;
  };
}

export interface TimerSnapshot {
  sessionId: string;
  state: SessionState;
  /** Negative once a practice run goes over its duration. */
  remainingSeconds: number;
  elapsedSeconds?: number;
  overSeconds?: number;
  /** Practice mode: the clock counts on past zero and never submits. */
  runsOver?: boolean;
  breaksUsed: number;
  maxBreaks: number;
  breakRemainingSeconds: number;
}

export interface FileEntry {
  name: string;
  path: string;
  isDir: boolean;
  size: number;
  mode: string;
  modAt: string;
}

export interface FileListResponse {
  path: string;
  entries: FileEntry[];
}

export interface FileReadResponse {
  path: string;
  content: string;
  size: number;
  /** The file is not UTF-8 text, so content is only an approximation and must not be saved. */
  binary?: boolean;
  /** Identifies the content, to notice when something else changes the file. */
  version?: string;
  /** The file still has the version that was asked about, so the content is left out. */
  unchanged?: boolean;
}

export type CheckStatus = 'passed' | 'failed' | 'error';

export interface CheckResult {
  checkId: string;
  description?: string;
  status?: CheckStatus;
  passed: boolean;
  score: number;
  maxScore: number;
  ran?: string;
  expected?: string;
  got?: string;
  error?: string;
  durationMs: number;
}

export interface QuestionCheckResult {
  questionId: string;
  title: string;
  type: string;
  domain: string;
  status?: CheckStatus;
  passed: boolean;
  incomplete?: boolean;
  errorCount?: number;
  score: number;
  maxScore: number;
  suggestedTimeSec?: number;
  timeSpentSec?: number;
  explanation?: string;
  checks?: CheckResult[];
}

export interface DomainScore {
  domainId: string;
  title: string;
  score: number;
  maxScore: number;
  percentage: number;
}

export interface CatalogSummary {
  url: string;
  name: string;
  description?: string;
  packCount: number;
  syncedAt: string;
  /** The catalog hasn't been downloaded yet, such as one added while offline. */
  pending?: boolean;
  /** Why the last download failed. */
  syncError?: string;
}

/** A scenario or collection in a catalog's pack. */
export interface CatalogItem {
  kind: 'Scenario' | 'Collection';
  id: string;
  title: string;
  summary?: string;
  difficulty?: string;
  duration?: string;
  tags?: string[];
  scenarioCount?: number;
  /** Programs the scenario may download, with one file per platform (os/arch). */
  tools?: CatalogTool[];
}

export interface CatalogTool {
  name: string;
  version: string;
  files: Record<string, { url: string; size: number }>;
}

export interface CatalogPackEntry {
  id: string;
  title: string;
  version: string;
  minAppVersion?: string;
  summary?: string;
  homepage?: string;
  contents?: CatalogItem[];
  source: string;
  ref?: string;
  subpath?: string;
  commit?: string;
  catalogUrl: string;
  catalogName: string;
  installed: boolean;
  compatible: boolean;
  incompatibilityReason?: string;
}

export interface CatalogsResponse {
  catalogs: CatalogSummary[];
  entries: CatalogPackEntry[];
  synced?: CatalogSummary[];
}

export interface Report {
  schemaVersion: string;
  sessionId?: string;
  packId: string;
  packTitle?: string;
  scenarioId: string;
  scenarioTitle: string;
  scenarioVersion?: string;
  scenarioHash?: string;
  mode?: SessionMode | string;
  /** The time limit, and the time spent outside breaks (more than the limit when a practice run went over). */
  durationSec?: number;
  timeTakenSec?: number;
  passingScore: number;
  passed: boolean;
  incomplete?: boolean;
  errorCount?: number;
  score: number;
  maxScore: number;
  percentage: number;
  domains: DomainScore[];
  questions: QuestionCheckResult[];
  generatedAt: string;
}

/** The boundary on the computer that an item crosses. */
export type HostArea = 'programs' | 'files' | 'env' | 'network' | 'system';

/** How much an item can expose: high can reach files, secrets or the computer. */
export type HostLevel = 'high' | 'caution' | 'info';

/**
 * How contained a scenario is: contained (sandboxed with the defaults, or containers only), more (asks for more than the
 * sandbox's defaults, or does something high risk) or unsandboxed.
 */
export type HostState = 'contained' | 'more' | 'unsandboxed';

/** How much of an area the scenario can reach. */
export type HostGrant = 'allowed' | 'limited' | 'blocked';

export interface AreaGrant {
  area: HostArea;
  grant: HostGrant;
  level: HostLevel;
}

/** What a person reads before a scenario runs on their computer. */
export interface HostReview {
  state: HostState;
  /** containers or sandbox for contained; pack (the scenario turns the sandbox off) or computer for unsandboxed. */
  why?: 'containers' | 'sandbox' | 'pack' | 'computer';
  /** What the scenario asks for beyond the sandbox's defaults, in a few words each, such as "use the internet". */
  asks?: string[];
  areas: AreaGrant[];
  items: HostItem[];
}

/** One thing a scenario does on this computer, shown before the person agrees to run it. */
export interface HostItem {
  area: HostArea;
  level: HostLevel;
  text: string;
  details?: string[];
}
