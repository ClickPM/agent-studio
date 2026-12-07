/** Loads one image resource (a texture, a decoded image) for a source URL. */
export type ImageResourceLoader<T> = (src: string) => Promise<T>;

/** Releases a resource the cache no longer holds. */
export type ImageResourceDisposer<T> = (resource: T) => void;

/**
 * Loads image resources once per source and remembers the result.
 *
 * Pixi v8's `Sprite.from(url)` only reads textures already in the Assets cache, so an
 * image node whose `src` was never loaded renders as an empty sprite. The canvas asks
 * this cache for the resource instead and redraws the node when `request` resolves.
 */
export class ImageResourceCache<T> {
  private readonly ready = new Map<string, T>();
  private readonly pending = new Map<string, Promise<T | null>>();
  private readonly failed = new Set<string>();
  private generation = 0;

  constructor(
    private readonly loader: ImageResourceLoader<T>,
    private readonly dispose?: ImageResourceDisposer<T>,
  ) {}

  /** The loaded resource, or undefined while it is loading, failed, or never requested. */
  get(src: string): T | undefined {
    return this.ready.get(src);
  }

  hasFailed(src: string): boolean {
    return this.failed.has(src);
  }

  /**
   * Starts loading `src` unless it is loaded, loading, or already failed. Resolves with
   * the resource, or null when the source is empty, failed to load, or the cache was
   * cleared while it was loading.
   */
  request(src: string): Promise<T | null> {
    const loaded = this.ready.get(src);
    if (loaded !== undefined) return Promise.resolve(loaded);
    if (!src || this.failed.has(src)) return Promise.resolve(null);
    const inFlight = this.pending.get(src);
    if (inFlight) return inFlight;

    const generation = this.generation;
    const load = this.loader(src).then(
      (resource) => {
        if (generation !== this.generation) {
          this.dispose?.(resource);
          return null;
        }
        this.pending.delete(src);
        this.ready.set(src, resource);
        return resource;
      },
      () => {
        if (generation !== this.generation) return null;
        this.pending.delete(src);
        this.failed.add(src);
        return null;
      },
    );
    this.pending.set(src, load);
    return load;
  }

  /** Disposes every loaded resource; loads still in flight resolve with null and are disposed. */
  clear(): void {
    this.generation += 1;
    if (this.dispose) for (const resource of this.ready.values()) this.dispose(resource);
    this.ready.clear();
    this.pending.clear();
    this.failed.clear();
  }
}
