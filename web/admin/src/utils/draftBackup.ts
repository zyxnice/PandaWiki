// Local backup of document drafts that are not saved yet, in this browser
// (IndexedDB). Kept free of React and UI imports so it can be unit tested in
// Node (tests/draft-backup.test.mjs, with an in-memory store).
//
// Rules:
// - One backup per user + knowledge base + document. Reading, listing and
//   clearing always go through the user id, so after another user logs in on
//   the same browser they never see (or restore) someone else's text.
// - A backup is written while there are unsaved changes and removed as soon
//   as the draft is saved. Backups older than BACKUP_MAX_AGE are dropped.
// - Writes and removals of one document run one after another, so a removal
//   after a successful save is never undone by a write that started before.
// - Two tabs of the same user editing the same document share its backup
//   (the last write wins). Each editor removes the backup only while it is
//   the one that wrote it last (writer), so a tab that saved never removes
//   the unsaved text of another tab.
// - A failed write is reported (quota / unavailable / error), never ignored:
//   the editor must not let the user believe their text is kept when it is
//   not.

/** Backups are dropped after 7 days. */
export const BACKUP_MAX_AGE = 7 * 24 * 60 * 60 * 1000;

export type DraftBackupKey = { userId: string; kbId: string; nodeId: string };

export type DraftBackup = DraftBackupKey & {
  key: string;
  name: string;
  content: string;
  /** content type of the document ('md' or 'html'); '' when unknown */
  contentType: string;
  /** the draft version the unsaved changes are based on ('' when unknown) */
  baseVersion: string;
  /** when the backup was written (ms since epoch, this browser's clock) */
  updatedAt: number;
  /** the editor (one per tab and load) that wrote it; absent in older backups */
  writer?: string;
};

export type BackupFailure = 'quota' | 'unavailable' | 'error';

export type BackupWriteResult =
  | { ok: true; updatedAt: number }
  | { ok: false; reason: BackupFailure };

/** Where the backups are kept (IndexedDB in the browser). */
export interface DraftBackupStore {
  get(key: string): Promise<DraftBackup | undefined>;
  put(record: DraftBackup): Promise<void>;
  delete(key: string): Promise<void>;
  /** deletes the record when match(record) is true, in one step; true if deleted */
  deleteIf(
    key: string,
    match: (record: DraftBackup) => boolean,
  ): Promise<boolean>;
  all(): Promise<DraftBackup[]>;
}

/** The storage itself cannot be used (no IndexedDB, blocked, private mode). */
export class BackupUnavailableError extends Error {}

export const backupKey = ({ userId, kbId, nodeId }: DraftBackupKey) =>
  JSON.stringify([userId, kbId, nodeId]);

export const backupFailureOf = (err: unknown): BackupFailure => {
  if (err instanceof BackupUnavailableError) return 'unavailable';
  const name = (err as { name?: unknown } | null)?.name;
  if (name === 'QuotaExceededError') return 'quota';
  if (name === 'InvalidStateError' || name === 'SecurityError') {
    return 'unavailable';
  }
  return 'error';
};

export const BACKUP_FAILURE_TEXT: Record<BackupFailure, string> = {
  quota: '浏览器存储空间不足',
  unavailable: '浏览器不允许本地存储',
  error: '写入出错',
};

type BackupInput = DraftBackupKey &
  Pick<
    DraftBackup,
    'name' | 'content' | 'contentType' | 'baseVersion' | 'writer'
  >;

export const createDraftBackup = ({
  store,
  now = Date.now,
  maxAge = BACKUP_MAX_AGE,
}: {
  store: DraftBackupStore;
  now?: () => number;
  maxAge?: number;
}) => {
  const queues = new Map<string, Promise<unknown>>();
  const enqueue = <T>(key: string, task: () => Promise<T>): Promise<T> => {
    const prev = queues.get(key) ?? Promise.resolve();
    const next = prev.then(task, task);
    const settled = next.catch(() => undefined);
    queues.set(key, settled);
    settled.then(() => {
      if (queues.get(key) === settled) queues.delete(key);
    });
    return next;
  };
  const expired = (b: DraftBackup) => now() - b.updatedAt > maxAge;

  return {
    write(input: BackupInput): Promise<BackupWriteResult> {
      const key = backupKey(input);
      const updatedAt = now();
      return enqueue(key, async () => {
        try {
          await store.put({ ...input, key, updatedAt });
          return { ok: true as const, updatedAt };
        } catch (err) {
          return { ok: false as const, reason: backupFailureOf(err) };
        }
      });
    },

    /** the user's backup of the document; null when none or expired */
    read(k: DraftBackupKey): Promise<DraftBackup | null> {
      const key = backupKey(k);
      return enqueue(key, async () => {
        const b = await store.get(key);
        if (!b || b.userId !== k.userId) return null;
        if (expired(b)) {
          await store.delete(key);
          return null;
        }
        return b;
      });
    },

    /**
     * The draft was saved (or the changes given up): the backup goes. With
     * writers, only while one of them wrote it last (another tab may have
     * written its own unsaved text since).
     */
    remove(k: DraftBackupKey, writers?: string[]): Promise<void> {
      const key = backupKey(k);
      if (!writers) return enqueue(key, () => store.delete(key));
      return enqueue(key, () =>
        store.deleteIf(key, r => !!r.writer && writers.includes(r.writer)),
      ).then(() => undefined);
    },

    /** the user's backups that are not expired, newest first */
    async listForUser(userId: string): Promise<DraftBackup[]> {
      if (!userId) return [];
      const list = await store.all();
      return list
        .filter(b => b.userId === userId && !expired(b))
        .sort((a, b) => b.updatedAt - a.updatedAt);
    },

    async removeForUser(userId: string): Promise<void> {
      if (!userId) return;
      const list = await store.all();
      await Promise.all(
        list
          .filter(b => b.userId === userId)
          .map(b => enqueue(b.key, () => store.delete(b.key))),
      );
    },

    /** drops backups older than maxAge, of every user */
    async purgeExpired(): Promise<number> {
      const list = await store.all();
      const old = list.filter(expired);
      await Promise.all(
        old.map(b => enqueue(b.key, () => store.delete(b.key))),
      );
      return old.length;
    },

    /** resolves when every write and removal queued so far is done */
    idle: (): Promise<unknown> => Promise.all([...queues.values()]),
  };
};

export type DraftBackupApi = ReturnType<typeof createDraftBackup>;

/** In-memory store (tests); quota: max total characters kept. */
export const createMemoryBackupStore = (
  opts: { quota?: number; unavailable?: boolean } = {},
): DraftBackupStore & { records: Map<string, DraftBackup> } => {
  const records = new Map<string, DraftBackup>();
  const size = () =>
    [...records.values()].reduce(
      (n, r) => n + r.content.length + r.name.length,
      0,
    );
  const check = () => {
    if (opts.unavailable) throw new BackupUnavailableError('no storage');
  };
  return {
    records,
    async get(key) {
      check();
      const r = records.get(key);
      return r && { ...r };
    },
    async put(record) {
      check();
      const prev = records.get(record.key);
      const used = size() - (prev ? prev.content.length + prev.name.length : 0);
      if (
        opts.quota !== undefined &&
        used + record.content.length + record.name.length > opts.quota
      ) {
        throw Object.assign(new Error('quota'), {
          name: 'QuotaExceededError',
        });
      }
      records.set(record.key, { ...record });
    },
    async delete(key) {
      check();
      records.delete(key);
    },
    async deleteIf(key, match) {
      check();
      const r = records.get(key);
      if (!r || !match({ ...r })) return false;
      records.delete(key);
      return true;
    },
    async all() {
      check();
      return [...records.values()].map(r => ({ ...r }));
    },
  };
};

const DB_NAME = 'pw-draft-backup';
const STORE = 'backups';

/** The browser store: one IndexedDB object store keyed by backupKey. */
export const createIndexedDBBackupStore = (
  factory: IDBFactory | undefined = typeof indexedDB === 'undefined'
    ? undefined
    : indexedDB,
): DraftBackupStore => {
  let db: Promise<IDBDatabase> | null = null;
  const open = () => {
    if (!factory) {
      return Promise.reject(new BackupUnavailableError('no IndexedDB'));
    }
    if (!db) {
      db = new Promise<IDBDatabase>((resolve, reject) => {
        let req: IDBOpenDBRequest;
        try {
          req = factory.open(DB_NAME, 1);
        } catch (err) {
          reject(new BackupUnavailableError(String(err)));
          return;
        }
        req.onupgradeneeded = () => {
          req.result.createObjectStore(STORE, { keyPath: 'key' });
        };
        req.onsuccess = () => {
          const opened = req.result;
          // another tab upgrading: let it, and open again next time
          opened.onversionchange = () => {
            opened.close();
            db = null;
          };
          resolve(opened);
        };
        req.onerror = () =>
          reject(new BackupUnavailableError(String(req.error)));
        req.onblocked = () =>
          reject(new BackupUnavailableError('IndexedDB blocked'));
      });
      db.catch(() => {
        db = null;
      });
    }
    return db;
  };
  const run = <T>(
    mode: IDBTransactionMode,
    action: (store: IDBObjectStore) => IDBRequest<T>,
  ): Promise<T> =>
    open().then(
      d =>
        new Promise<T>((resolve, reject) => {
          const tx = d.transaction(STORE, mode);
          const req = action(tx.objectStore(STORE));
          // resolved when the transaction committed: only then is a write
          // really kept (a quota error may come at commit)
          tx.oncomplete = () => resolve(req.result);
          tx.onerror = () => reject(tx.error || req.error);
          tx.onabort = () => reject(tx.error || req.error);
        }),
    );
  return {
    get: key =>
      run('readonly', s => s.get(key) as IDBRequest<DraftBackup | undefined>),
    put: record => run('readwrite', s => s.put(record)).then(() => undefined),
    delete: key => run('readwrite', s => s.delete(key)).then(() => undefined),
    // read and delete in one readwrite transaction: another tab's write to
    // the same key cannot come in between
    deleteIf: (key, match) =>
      open().then(
        d =>
          new Promise<boolean>((resolve, reject) => {
            const tx = d.transaction(STORE, 'readwrite');
            const s = tx.objectStore(STORE);
            let deleted = false;
            const req = s.get(key) as IDBRequest<DraftBackup | undefined>;
            req.onsuccess = () => {
              if (req.result && match(req.result)) {
                s.delete(key);
                deleted = true;
              }
            };
            tx.oncomplete = () => resolve(deleted);
            tx.onerror = () => reject(tx.error || req.error);
            tx.onabort = () => reject(tx.error || req.error);
          }),
      ),
    all: () => run('readonly', s => s.getAll() as IDBRequest<DraftBackup[]>),
  };
};

let browserBackup: DraftBackupApi | null = null;
/** The backups of this browser (one instance per page). */
export const getBrowserDraftBackup = () => {
  if (!browserBackup) {
    browserBackup = createDraftBackup({ store: createIndexedDBBackupStore() });
  }
  return browserBackup;
};
