import crypto from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';

export const PBSSR_GENERATIONS_DIR = '.pbssr-generations';

let tempFileSeq = 0;

/**
 * Atomically write a file by writing to a sibling temp file in the same directory and renaming.
 */
export function atomicWriteFile(targetAbs: string, content: string | Uint8Array): void {
  const dir = path.dirname(targetAbs);
  fs.mkdirSync(dir, { recursive: true });
  const tmpPath = path.join(dir, `.${path.basename(targetAbs)}.${process.pid}.${++tempFileSeq}.${crypto.randomBytes(4).toString('hex')}.tmp`);
  try {
    fs.writeFileSync(tmpPath, content);
    fs.renameSync(tmpPath, targetAbs);
  } catch (err) {
    fs.rmSync(tmpPath, { force: true });
    throw err;
  }
}

const STALE_STAGE_MS = 24 * 60 * 60 * 1000;

/**
 * Remove stage directories left behind by an interrupted process. Active
 * builds keep their stage directory fresh, so only day-old leftovers are
 * eligible. Errors are ignored: cleanup is best-effort housekeeping.
 */
function pruneStaleStageDirs(generationsRoot: string): void {
  let entries: fs.Dirent[];
  try {
    entries = fs.readdirSync(generationsRoot, { withFileTypes: true });
  } catch {
    return;
  }
  const cutoff = Date.now() - STALE_STAGE_MS;
  for (const entry of entries) {
    if (!entry.isDirectory() || !entry.name.startsWith('.stage-')) continue;
    const staleDir = path.join(generationsRoot, entry.name);
    try {
      if (fs.statSync(staleDir).mtimeMs < cutoff) {
        fs.rmSync(staleDir, { recursive: true, force: true });
      }
    } catch {
      // Best effort only; a concurrent cleanup or permission error is ignored.
    }
  }
}

/**
 * Create a unique staging directory inside the generation root. The final
 * rename keeps the same path depth so relative source map paths stay valid.
 */
export function createGojaStageDir(targetDirAbs: string, fileName: string): { stageDir: string; stagedOutAbs: string } {
  const generationsRoot = path.join(targetDirAbs, PBSSR_GENERATIONS_DIR);
  pruneStaleStageDirs(generationsRoot);
  const stageTag = `.stage-${process.pid}-${++tempFileSeq}-${crypto.randomBytes(4).toString('hex')}`;
  const stageDir = path.join(generationsRoot, stageTag);
  fs.mkdirSync(stageDir, { recursive: true });
  return { stageDir, stagedOutAbs: path.join(stageDir, fileName) };
}

export interface PublishStagedGojaRevisionOptions {
  rootOutDirAbs: string;
  outAbs: string;
  stagedOutAbs: string;
  stageDir: string;
  sourcemap: boolean;
  manifest?: {
    path: string;
    data: Record<string, unknown>;
  };
  template?: { path: string; content: string };
}

function toPosixPath(value: string): string {
  return value.split(path.sep).join('/');
}

function portablePath(manifestPath: string, field: string, value: unknown, required: boolean): string | undefined {
  if (value === undefined || value === '') {
    if (required) throw new Error(`pb-ssr: build manifest ${manifestPath} is missing required field ${field}`);
    return undefined;
  }
  if (
    typeof value !== 'string' ||
    value === '.' ||
    value.startsWith('/') ||
    value.includes('\\') ||
    value.includes('\0') ||
    value.split('/').some((part) => part === '' || part === '.' || part === '..')
  ) {
    throw new Error(`pb-ssr: build manifest ${manifestPath} has invalid portable path ${JSON.stringify(value)} in ${field}`);
  }
  return value;
}

function validatePublishManifest(manifestPath: string, data: Record<string, unknown>): Record<string, unknown> {
  const manifest = { ...data };
  const fail = (message: string): never => {
    throw new Error(`pb-ssr: build manifest ${manifestPath}: ${message}`);
  };
  if (manifest.version !== 2) fail(`unsupported version ${JSON.stringify(manifest.version)} (expected 2)`);
  const kind = manifest.kind;
  if (kind !== 'ssr' && kind !== 'email' && kind !== 'library') fail(`invalid kind ${JSON.stringify(kind)}`);
  if (typeof manifest.global !== 'string' || !manifest.global.trim()) fail('missing required field global');
  const entry = portablePath(manifestPath, 'entry', manifest.entry, true)!;
  const template = portablePath(manifestPath, 'template', manifest.template, kind === 'ssr');
  const clientDir = portablePath(manifestPath, 'clientDir', manifest.clientDir, false);
  if (manifest.requires !== undefined && (!Array.isArray(manifest.requires) || manifest.requires.some((item) => typeof item !== 'string'))) {
    fail('requires must be an array of capability ID strings');
  }

  const generation = manifest.generation as Record<string, unknown> | undefined;
  if (generation !== undefined) {
    if (!generation || typeof generation !== 'object' || Array.isArray(generation)) fail('generation must be an object');
    if (typeof generation.id !== 'string' || !/^[A-Za-z0-9._-]+$/.test(generation.id)) fail('invalid generation id');
    const dir = portablePath(manifestPath, 'generation.dir', generation.dir, true)!;
    const genEntry = portablePath(manifestPath, 'generation.entry', generation.entry, true)!;
    const genTemplate = portablePath(manifestPath, 'generation.template', generation.template, kind === 'ssr');
    const genMap = portablePath(manifestPath, 'generation.map', generation.map, false);
    for (const [field, value] of [['generation.entry', genEntry], ['generation.template', genTemplate], ['generation.map', genMap]] as const) {
      if (value !== undefined && !value.startsWith(`${dir}/`)) fail(`${field} must live inside generation.dir ${JSON.stringify(dir)}`);
    }
    if (clientDir) {
      for (const value of [genEntry, genTemplate, genMap]) {
        if (value && (value === clientDir || value.startsWith(`${clientDir}/`))) {
          fail(`generation path ${JSON.stringify(value)} overlaps clientDir ${JSON.stringify(clientDir)}`);
        }
      }
    }
  }
  if (clientDir) {
    const first = clientDir.split('/')[0]?.toLowerCase();
    if (first === 'server') fail(`clientDir ${JSON.stringify(clientDir)} overlaps private server directory`);
    const privatePaths = [
      entry,
      `${entry}.map`,
      'server/pbssr-manifest.json',
      'server/ssr/pbssr-manifest.json',
      'server/email/pbssr-manifest.json',
      'server/library/pbssr-manifest.json',
    ];
    if (generation && typeof generation === 'object') {
      privatePaths.push(
        typeof generation.dir === 'string' ? generation.dir : '',
        typeof generation.entry === 'string' ? generation.entry : '',
        typeof generation.map === 'string' ? generation.map : '',
        typeof generation.template === 'string' ? generation.template : '',
      );
    }
    for (const privatePath of privatePaths) {
      if (!privatePath) continue;
      if (privatePath === clientDir || privatePath.startsWith(`${clientDir}/`)) {
        fail(`private path ${JSON.stringify(privatePath)} overlaps clientDir ${JSON.stringify(clientDir)}`);
      }
    }
  }
  return manifest;
}

function assertStagedFile(filePath: string, label: string): void {
  const stat = fs.lstatSync(filePath, { throwIfNoEntry: false });
  if (!stat || !stat.isFile()) throw new Error(`pb-ssr: build did not produce expected ${label} ${filePath}`);
  if (stat.size === 0) throw new Error(`pb-ssr: build produced an empty ${label} ${filePath}`);
}

function validateStagedMap(mapPath: string): void {
  assertStagedFile(mapPath, 'source map');
  let parsed: unknown;
  try {
    parsed = JSON.parse(fs.readFileSync(mapPath, 'utf8'));
  } catch (error) {
    throw new Error(`pb-ssr: staged source map ${mapPath} is not valid JSON: ${error instanceof Error ? error.message : String(error)}`);
  }
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed) || (parsed as { version?: unknown }).version !== 3) {
    throw new Error(`pb-ssr: staged source map ${mapPath} is not a valid version 3 source map`);
  }
}

function atomicLinkOrCopy(targetAbs: string, sourceAbs: string): void {
  const dir = path.dirname(targetAbs);
  fs.mkdirSync(dir, { recursive: true });
  const tmpPath = path.join(dir, `.${path.basename(targetAbs)}.${process.pid}.${++tempFileSeq}.${crypto.randomBytes(4).toString('hex')}.tmp`);
  try {
    try {
      fs.linkSync(sourceAbs, tmpPath);
    } catch {
      fs.writeFileSync(tmpPath, fs.readFileSync(sourceAbs));
    }
    fs.renameSync(tmpPath, targetAbs);
  } catch (error) {
    fs.rmSync(tmpPath, { force: true });
    throw error;
  }
}

function stableBundleContents(generationBundleAbs: string, fileName: string, generationMapFromStable: string): string | Uint8Array {
  const contents = fs.readFileSync(generationBundleAbs);
  const marker = `//# sourceMappingURL=${fileName}.map`;
  const text = contents.toString('utf8');
  return text.includes(marker) ? text.replace(marker, `//# sourceMappingURL=${generationMapFromStable}`) : contents;
}

function canonicalJSONValue(value: unknown): unknown {
  if (Array.isArray(value)) return value.map(canonicalJSONValue);
  if (value && typeof value === 'object') {
    const sorted: Record<string, unknown> = {};
    for (const key of Object.keys(value as Record<string, unknown>).sort()) {
      const item = (value as Record<string, unknown>)[key];
      if (item !== undefined) sorted[key] = canonicalJSONValue(item);
    }
    return sorted;
  }
  return value;
}

function jsonEqual(a: unknown, b: unknown): boolean {
  return JSON.stringify(canonicalJSONValue(a)) === JSON.stringify(canonicalJSONValue(b));
}

/**
 * Return true when the staged target bytes and manifest base are byte-identical
 * to the active generation and all stable compatibility files still exist.
 * Reusing the active generation prevents unrelated target rebuilds from
 * advancing a target's revision or invalidating response caches.
 */
function activeGenerationIsIdentical(opts: PublishStagedGojaRevisionOptions, targetDir: string, fileName: string): boolean {
  const manifest = opts.manifest;
  if (!manifest) return false;
  let existing: Record<string, unknown>;
  try {
    const parsed: unknown = JSON.parse(fs.readFileSync(manifest.path, 'utf8'));
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return false;
    existing = parsed as Record<string, unknown>;
  } catch {
    return false;
  }
  const kind = manifest.data.kind;
  if (existing.version !== 2 || existing.kind !== kind) return false;
  const generation = existing.generation as Record<string, unknown> | undefined;
  if (!generation || typeof generation !== 'object' || Array.isArray(generation)) return false;
  if (
    typeof generation.id !== 'string' ||
    typeof generation.dir !== 'string' ||
    typeof generation.entry !== 'string'
  ) {
    return false;
  }
  const stagedBase = { ...manifest.data };
  delete stagedBase.generation;
  const existingBase = { ...existing };
  delete existingBase.generation;
  if (!jsonEqual(stagedBase, existingBase)) return false;

  const rootOutDirAbs = opts.rootOutDirAbs;
  const resolveRelative = (relative: string): string | null => {
    if (
      typeof relative !== 'string' ||
      relative === '' ||
      relative === '.' ||
      relative.startsWith('/') ||
      relative.includes('\\') ||
      relative.includes('\0') ||
      relative.split('/').some((part) => part === '' || part === '.' || part === '..')
    ) {
      return null;
    }
    return path.resolve(rootOutDirAbs, ...relative.split('/'));
  };
  const genDirAbs = resolveRelative(generation.dir);
  const genEntryAbs = resolveRelative(generation.entry);
  if (!genDirAbs || !genEntryAbs || !genEntryAbs.startsWith(`${genDirAbs}${path.sep}`)) return false;

  try {
    const stagedBundle = fs.readFileSync(opts.stagedOutAbs);
    if (!fs.readFileSync(genEntryAbs).equals(stagedBundle)) return false;
    if (opts.sourcemap) {
      const stagedMap = fs.readFileSync(`${opts.stagedOutAbs}.map`);
      const genMap = typeof generation.map === 'string' ? resolveRelative(generation.map) : null;
      if (!genMap || !fs.existsSync(genMap) || !fs.readFileSync(genMap).equals(stagedMap)) return false;
      const stableMap = `${opts.outAbs}.map`;
      if (!fs.existsSync(stableMap)) return false;
    } else {
      if (generation.map !== undefined) return false;
    }
    const stableOut = path.join(targetDir, fileName);
    if (!fs.existsSync(stableOut)) return false;
    if (opts.template) {
      const genTemplate = typeof generation.template === 'string' ? resolveRelative(generation.template) : null;
      if (!genTemplate || !fs.existsSync(genTemplate)) return false;
      if (!fs.readFileSync(genTemplate).equals(Buffer.from(opts.template.content))) return false;
      if (!fs.existsSync(opts.template.path)) return false;
      if (!fs.readFileSync(opts.template.path).equals(Buffer.from(opts.template.content))) return false;
    } else if (generation.template !== undefined) {
      return false;
    }
  } catch {
    return false;
  }
  return true;
}

interface StableBackup {
  target: string;
  backup?: string;
}

function backupRegularFile(target: string, tag: string): StableBackup {
  const stat = fs.lstatSync(target, { throwIfNoEntry: false });
  if (!stat) return { target };
  if (!stat.isFile()) throw new Error(`pb-ssr: expected a regular file at stable path ${target}`);
  const backup = path.join(path.dirname(target), `.${path.basename(target)}.${tag}.bak`);
  try {
    // Prefer a metadata-only hardlink; fall back to copying on filesystems
    // that do not support hardlinks.
    fs.linkSync(target, backup);
  } catch {
    fs.copyFileSync(target, backup, fs.constants.COPYFILE_EXCL);
  }
  return { target, backup };
}

/**
 * Publish a completely built and validated revision from a staging directory.
 *
 * The immutable revision lives in `<targetDir>/.pbssr-generations/<id>/`.
 * Publication commits by atomically replacing the regular `pbssr-manifest.json`
 * pointer, whose `generation` paths all address files inside that directory.
 * Stable artifacts are updated atomically after the commit and
 * backed by metadata-only hardlinks for failure rollback, so the happy path
 * does not read old bundles or source maps.
 */
export function publishStagedGojaRevision(opts: PublishStagedGojaRevisionOptions): void {
  const targetDir = path.dirname(opts.outAbs);
  const fileName = path.basename(opts.outAbs);
  const stagedMapAbs = `${opts.stagedOutAbs}.map`;

  assertStagedFile(opts.stagedOutAbs, 'bundle');
  if (opts.sourcemap) validateStagedMap(stagedMapAbs);

  if (activeGenerationIsIdentical(opts, targetDir, fileName)) {
    // No-op publication: keep the active generation, revision, and manifest
    // pointer unchanged. The caller removes the staging directory.
    return;
  }

  const generationId = `gen-${Date.now().toString(36)}-${process.pid.toString(36)}-${crypto.randomBytes(4).toString('hex')}`;
  const backupTag = `pbssr-${generationId}`;
  const generationsRoot = path.join(targetDir, PBSSR_GENERATIONS_DIR);
  const finalGenDir = path.join(generationsRoot, generationId);
  const genDirRelative = toPosixPath(path.relative(opts.rootOutDirAbs, finalGenDir));
  const genEntryRelative = toPosixPath(path.relative(opts.rootOutDirAbs, path.join(finalGenDir, fileName)));
  const genMapRelative = `${genEntryRelative}.map`;

  let templateName: string | undefined;
  if (opts.template) {
    templateName = path.basename(opts.template.path) || 'index.html';
    if (templateName === fileName || templateName === `${fileName}.map` || templateName === 'pbssr-manifest.json') {
      templateName = `template-${templateName}`;
    }
    fs.writeFileSync(path.join(opts.stageDir, templateName), opts.template.content);
  }
  const genTemplateRelative = templateName === undefined
    ? undefined
    : toPosixPath(path.relative(opts.rootOutDirAbs, path.join(finalGenDir, templateName)));

  let manifestContents: string | undefined;
  if (opts.manifest) {
    const base = { ...opts.manifest.data };
    delete base.generation;
    const generation: Record<string, unknown> = { id: generationId, dir: genDirRelative, entry: genEntryRelative };
    if (opts.sourcemap) generation.map = genMapRelative;
    if (genTemplateRelative) generation.template = genTemplateRelative;
    const validated = validatePublishManifest(opts.manifest.path, { ...base, generation });
    manifestContents = JSON.stringify(validated, null, 2) + '\n';
    fs.writeFileSync(path.join(opts.stageDir, path.basename(opts.manifest.path)), manifestContents);
  }

  fs.mkdirSync(generationsRoot, { recursive: true });
  fs.renameSync(opts.stageDir, finalGenDir);

  const backups: StableBackup[] = [];
  let rollbackFailed = false;
  try {
    if (opts.manifest) {
      backups.push(backupRegularFile(opts.manifest.path, backupTag));
      // Single atomic commit point for all generation-aware readers.
      atomicWriteFile(opts.manifest.path, manifestContents ?? '');
    }
    const stableMapUrl = toPosixPath(path.relative(targetDir, path.join(finalGenDir, `${fileName}.map`)));
    backups.push(backupRegularFile(opts.outAbs, backupTag));
    atomicWriteFile(opts.outAbs, stableBundleContents(path.join(finalGenDir, fileName), fileName, stableMapUrl));
    backups.push(backupRegularFile(`${opts.outAbs}.map`, backupTag));
    if (opts.sourcemap) {
      atomicLinkOrCopy(`${opts.outAbs}.map`, path.join(finalGenDir, `${fileName}.map`));
    } else {
      fs.rmSync(`${opts.outAbs}.map`, { force: true });
    }
    if (opts.template) {
      backups.push(backupRegularFile(opts.template.path, backupTag));
      atomicWriteFile(opts.template.path, opts.template.content);
    }
  } catch (error) {
    const rollbackErrors: string[] = [];
    for (const record of backups.reverse()) {
      try {
        if (record.backup) {
          // Copy back instead of renaming so rollback still succeeds when the
          // original failure was a persistent rename error at this target.
          fs.copyFileSync(record.backup, record.target);
          fs.rmSync(record.backup, { force: true });
          record.backup = undefined;
        } else {
          fs.rmSync(record.target, { force: true });
        }
      } catch (rollbackError) {
        rollbackFailed = true;
        rollbackErrors.push(`${record.target}${record.backup ? ` (backup at ${record.backup})` : ''}: ${String(rollbackError)}`);
      }
    }
    try {
      fs.rmSync(finalGenDir, { recursive: true, force: true });
    } catch {
      // Keep the immutable directory if cleanup races with an external reader.
    }
    if (rollbackErrors.length > 0) {
      throw new Error(`${String(error)}. Artifact rollback failed for ${rollbackErrors.join(', ')}`);
    }
    throw error;
  } finally {
    if (!rollbackFailed) {
      for (const record of backups) {
        if (record.backup) fs.rmSync(record.backup, { force: true });
      }
    }
  }
}
