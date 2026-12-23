// Stands in for next/navigation and @cap.js/widget in contribute-editor.tsx.
export const route = { params: {} as Record<string, string[]>, search: '' };
export const useParams = () => route.params;
export const useSearchParams = () => new URLSearchParams(route.search);
export const usePathname = () =>
  route.params.id ? `/node/${route.params.id[0]}` : '/node';
export const redirect = () => {
  throw new Error('NEXT_REDIRECT');
};
/** how often a captcha was solved, and how long each one takes in turn (ms) */
export const captcha = { solved: 0, takes: [] as number[] };
export default class Cap {
  solve = async () => {
    captcha.solved++;
    const ms = captcha.takes.shift();
    if (ms) await new Promise(resolve => setTimeout(resolve, ms));
    return { token: `captcha ${captcha.solved}` };
  };
}
