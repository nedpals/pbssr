import fs from 'node:fs';
import path from 'node:path';
import type { BuildOptions, Plugin, ResolvedConfig } from 'vite';
import {
  buildGojaBundle,
  createGojaStageDir,
  filterInheritedPlugins,
  publishStagedGojaRevision,
  resolvePluginOptions,
} from './vite-internal.js';
import {
  buildTargetManifestData,
  createAdapterVirtualPlugin,
  type ResolvedPbSsrConfig,
  type ResolvedPbSsrTarget,
  type ValidatedTargetLayout,
  resolveTargetEntryPath,
} from './vite-config.js';

export interface TargetStaging {
  stageDir: string;
  stagedOutAbs: string;
  outAbs: string;
  manifestPathAbs: string;
}

export interface StagedTarget {
  target: ResolvedPbSsrTarget;
  staging: TargetStaging;
  manifestData: Record<string, unknown>;
  template?: { path: string; content: string };
}

export function createTargetStaging(
  target: ResolvedPbSsrTarget,
  rootOutDirAbs: string,
): TargetStaging {
  const outAbs = path.resolve(rootOutDirAbs, target.outFile);
  const { stageDir, stagedOutAbs } = createGojaStageDir(path.dirname(outAbs), path.basename(outAbs));
  return {
    stageDir,
    stagedOutAbs,
    outAbs,
    manifestPathAbs: path.resolve(rootOutDirAbs, target.manifestPath),
  };
}

export function stagedTargetFrom(
  target: ResolvedPbSsrTarget,
  rootOutDirAbs: string,
  staging: TargetStaging,
  manifestData: Record<string, unknown>,
  template?: { path: string; content: string },
): StagedTarget {
  return {
    target,
    staging: {
      ...staging,
      manifestPathAbs: path.resolve(rootOutDirAbs, target.manifestPath),
    },
    manifestData,
    template,
  };
}

export async function resolveTargetBuildPlugins(
  target: ResolvedPbSsrTarget,
  resolvedConfig: ResolvedConfig,
): Promise<Plugin[]> {
  if (target.kind === 'ssr') {
    const adapterPlugin = createAdapterVirtualPlugin(target, () => resolvedConfig.root);
    const base = target.pluginsFactory
      ? await resolvePluginOptions(target.pluginsFactory())
      : target.freshPluginsFactory
        ? await resolvePluginOptions(target.freshPluginsFactory())
        : filterInheritedPlugins(resolvedConfig.plugins, target.excludePlugins);
    return adapterPlugin ? [adapterPlugin, ...base] : base;
  }
  if (target.freshPluginsFactory) {
    return resolvePluginOptions(target.freshPluginsFactory());
  }
  return [];
}

export interface StageGojaTargetOptions {
  resolvedConfig: ResolvedConfig;
  rootOutDirAbs: string;
  target: ResolvedPbSsrTarget;
  entryAbs: string;
  plugins: Plugin[];
  template?: { path: string; content: string };
  jsxAutomatic?: boolean;
  minify?: BuildOptions['minify'];
  clientDirRelative?: string;
}

export async function stageGojaTarget(opts: StageGojaTargetOptions): Promise<StagedTarget> {
  const staging = createTargetStaging(opts.target, opts.rootOutDirAbs);
  try {
    await buildGojaBundle({
      resolvedConfig: opts.resolvedConfig,
      entryAbs: opts.entryAbs,
      outAbs: staging.stagedOutAbs,
      globalName: opts.target.globalName,
      target: opts.target.target,
      conditions: opts.target.conditions,
      sourcemap: opts.target.sourcemap,
      define: opts.target.define,
      clientOnlyPackages: opts.target.clientOnlyPackages,
      clientStubs: opts.target.clientStubs,
      polyfills: opts.target.polyfills,
      nativeModules: opts.target.nativeModules,
      enforceBoundaries: opts.target.enforceBoundaries,
      plugins: opts.plugins,
      jsxAutomatic: opts.jsxAutomatic,
      minify: opts.minify,
    });
  } catch (error) {
    fs.rmSync(staging.stageDir, { recursive: true, force: true });
    throw error;
  }
  const manifestData = buildTargetManifestData(opts.target, opts.clientDirRelative ?? 'client');
  return stagedTargetFrom(opts.target, opts.rootOutDirAbs, staging, manifestData, opts.template);
}

export function publishStagedTarget(staged: StagedTarget, rootOutDirAbs: string): void {
  const { target, staging } = staged;
  try {
    publishStagedGojaRevision({
      rootOutDirAbs,
      outAbs: staging.outAbs,
      stagedOutAbs: staging.stagedOutAbs,
      stageDir: staging.stageDir,
      sourcemap: target.sourcemap,
      manifest: {
        path: staging.manifestPathAbs,
        data: staged.manifestData,
      },
      template: staged.template,
    });
  } finally {
    fs.rmSync(staging.stageDir, { recursive: true, force: true });
  }
}

export function cleanupStagedTargets(staged: readonly StagedTarget[]): void {
  for (const item of staged) {
    try {
      fs.rmSync(item.staging.stageDir, { recursive: true, force: true });
    } catch {
      // Best-effort cleanup; build already failed or published.
    }
  }
}

export interface ProductionBuildOptions {
  resolvedConfig: ResolvedConfig;
  resolved: ResolvedPbSsrConfig;
  layout: ValidatedTargetLayout;
}

/**
 * Stage every enabled target first, then publish each target's immutable
 * generation. If any target fails to build, no target is published and all
 * staging directories are removed.
 */
export async function buildAndPublishAllTargets(opts: ProductionBuildOptions): Promise<void> {
  const { resolvedConfig, resolved, layout } = opts;
  const rootOutDirAbs = layout.rootOutDirAbs;
  const clientOutDirAbs = path.join(rootOutDirAbs, ...layout.clientDirRelative.split('/'));
  const templatePath = path.join(clientOutDirAbs, 'index.html');

  let ssrTemplate: { path: string; content: string } | undefined;
  if (resolved.byKind.ssr) {
    if (!fs.existsSync(templatePath)) {
      throw new Error(
        `pb-ssr: client template ${templatePath} was not produced before SSR publication (check the Vite client build output)`,
      );
    }
    ssrTemplate = { path: templatePath, content: fs.readFileSync(templatePath, 'utf8') };
  }

  const staged: StagedTarget[] = [];
  try {
    for (const target of resolved.targets) {
      const entryAbs = resolveTargetEntryPath(resolvedConfig.root, target);
      const plugins = await resolveTargetBuildPlugins(target, resolvedConfig);
      const item = await stageGojaTarget({
        resolvedConfig,
        rootOutDirAbs,
        target,
        entryAbs,
        plugins,
        template: target.kind === 'ssr' ? ssrTemplate : undefined,
        jsxAutomatic: target.kind === 'email',
        clientDirRelative: layout.clientDirRelative,
      });
      staged.push(item);
    }
  } catch (error) {
    cleanupStagedTargets(staged);
    throw error;
  }

  let published = 0;
  try {
    for (const item of staged) {
      publishStagedTarget(item, rootOutDirAbs);
      published += 1;
    }
  } catch (error) {
    cleanupStagedTargets(staged.slice(published));
    throw error;
  }
}

export interface PrimaryTargetBuildOptions {
  resolvedConfig: ResolvedConfig;
  resolved: ResolvedPbSsrConfig;
  layout: ValidatedTargetLayout;
  primary: {
    target: ResolvedPbSsrTarget;
    staging: TargetStaging;
  };
}

/**
 * Publish the primary non-SSR target already staged by Vite's main build and
 * stage/publish any secondary targets. On failure, all unpublished staging
 * directories (including the primary stage) are removed and nothing from the
 * failed build replaces a last-good generation.
 */
export async function buildAndPublishPrimaryTarget(opts: PrimaryTargetBuildOptions): Promise<void> {
  const { resolvedConfig, resolved, layout, primary } = opts;
  const rootOutDirAbs = layout.rootOutDirAbs;
  const secondaryStages: StagedTarget[] = [];
  try {
    const secondaryTargets = resolved.targets.filter((target) => target !== primary.target);
    for (const target of secondaryTargets) {
      const entryAbs = resolveTargetEntryPath(resolvedConfig.root, target);
      const plugins = await resolveTargetBuildPlugins(target, resolvedConfig);
      const item = await stageGojaTarget({
        resolvedConfig,
        rootOutDirAbs,
        target,
        entryAbs,
        plugins,
        template: undefined,
        jsxAutomatic: target.kind === 'email',
        clientDirRelative: layout.clientDirRelative,
      });
      secondaryStages.push(item);
    }

    const primaryItem = stagedTargetFrom(
      primary.target,
      rootOutDirAbs,
      primary.staging,
      buildTargetManifestData(primary.target, layout.clientDirRelative),
    );
    publishStagedTarget(primaryItem, rootOutDirAbs);
    for (const item of secondaryStages) {
      publishStagedTarget(item, rootOutDirAbs);
    }
  } catch (error) {
    try {
      fs.rmSync(primary.staging.stageDir, { recursive: true, force: true });
    } catch {
      // Best-effort cleanup.
    }
    cleanupStagedTargets(secondaryStages);
    throw error;
  }
}
