// Stand-ins for the parts of the document page and the contribution editor
// around SourceFallback (data loading, routing, the rest of the page), used by
// tests/pages/source-fallback.tsx; tests/source-fallback.test.mjs maps the
// app's imports to these.
import { Editor, useTiptap, type UseTiptapReturn } from '@ctzhian/tiptap';

export const FAIL_MARK = 'FORCE_PARSE_FAIL';

type Detail = {
  id: string;
  /** a document: the contribution editor does not open folders */
  type: 2;
  content: string;
  meta: { content_type: 'md' | 'html' };
};
let detail: Detail = {
  id: '',
  type: 2,
  content: '',
  meta: { content_type: 'html' },
};
// the route parameters stay the same object while the page shows one
// document, as with Next.js (the contribution editor reloads when they change)
let params = { id: [''] };
/** the document the stubbed request and route return */
export const setDetail = (value: Omit<Detail, 'type'>) => {
  detail = { ...value, type: 2 };
  params = { id: [value.id] };
};

export const Nothing = () => null;

// @/provider: copying disabled, desktop layout
const store = {
  kbDetail: { settings: { copy_setting: 'disabled' } },
  mobile: false,
  catalogWidth: 260,
};
export const useStore = () => store;

// @/hooks/useBasePath
export const useBasePath = () => '';

// @/utils
export const copyText = () => {};

// next/navigation
export const usePathname = () => `/node/${detail.id}`;
// the contribution editor reads id[0] (a catch-all route)
export const useParams = () => params;
export const useSearchParams = () => new URLSearchParams();

// @/request/ShareNode
export const getShareV1NodeDetail = () => Promise.resolve({ ...detail });
export const getShareV1NodeList = () => Promise.resolve([]);

// '..' in views/editor/edit
export const useWrapContext = () => ({
  nodeDetail: null,
  setNodeDetail: () => {},
});

// views/node/DocContent: the body, marked like the real one
export const DocContent = ({ editorRef }: { editorRef: UseTiptapReturn }) => (
  <div data-copy-protected=''>
    {editorRef.editor && <Editor editor={editorRef.editor} />}
  </div>
);

// views/editor/edit/Wrap: opens the document with the same editor options
export const Wrap = ({ detail: value }: { detail: Detail }) => {
  const isMarkdown = value.meta?.content_type === 'md';
  const editorRef = useTiptap({
    immediatelyRender: false,
    editable: !isMarkdown,
    contentType: isMarkdown ? 'markdown' : 'html',
    baseUrl: '',
    content: value?.content || '',
    exclude: ['invisibleCharacters', 'youtube', 'mention'],
  });
  return (
    <div data-testid='wrap'>
      {editorRef.editor && <Editor editor={editorRef.editor} />}
    </div>
  );
};
