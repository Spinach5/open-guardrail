import { release } from './release.mjs';

// The site describes the published tag, even while main prepares a new release.
const prefix = `open-guardrail-${release.tag.replace(/^v/, '')}-`;
const macLabels = {arm64: 'Apple Silicon', amd64: 'Intel'};
export const nativePlatforms = release.assets
  .filter(({name}) => name.startsWith(prefix) && name.endsWith('.tar.gz'))
  .map(({name,url}) => {
    const key = name.slice(prefix.length, -'.tar.gz'.length);
    const [os, arch] = key.split('-');
    const label = os === 'darwin' ? `macOS · ${macLabels[arch] ?? arch}`
      : os === 'linux' ? `Linux · ${arch}` : key;
    return {key,label,url};
  })
  // Keep macOS first, with Apple Silicon before Intel.
  .sort((a,b) => a.key.split('-')[0].localeCompare(b.key.split('-')[0], 'en') ||
    a.label.localeCompare(b.label, 'en'));

export function downloadForPlatform(key) {
  return nativePlatforms.find(platform => platform.key === key)?.url ?? null;
}
