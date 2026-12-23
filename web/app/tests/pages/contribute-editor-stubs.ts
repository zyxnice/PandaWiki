// Stands in for next/navigation and @cap.js/widget in contribute-editor.tsx.
export const route = { params: {} as Record<string, string[]>, search: '' };
export const useParams = () => route.params;
export const useSearchParams = () => new URLSearchParams(route.search);
export const usePathname = () =>
  route.params.id ? `/node/${route.params.id[0]}` : '/node';
export const redirect = () => {
  throw new Error('NEXT_REDIRECT');
};
export default class Cap {
  solve = async () => ({ token: 'captcha' });
}
