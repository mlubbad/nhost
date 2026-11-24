import { pick, useGraphiQL, useGraphiQLActions } from '@graphiql/react';
import { useCallback } from 'react';

const sameQuery = (
  a: string | null | undefined,
  b: string | null | undefined,
) => (a ?? '').trim() === (b ?? '').trim();

/**
 * Opens a query without touching the tab you're on: an open tab with the same
 * query becomes active, otherwise it opens in a new tab. The returned function
 * returns false when the query was already open. Call it inside
 * `GraphiQLProvider`.
 */
export default function useOpenQueryInTab() {
  const { tabs, queryEditor, variableEditor } = useGraphiQL(
    pick('tabs', 'queryEditor', 'variableEditor'),
  );
  const { addTab, changeTab, stop } = useGraphiQLActions();

  return useCallback(
    (query: string, variables?: string | null) => {
      const openTabIndex = tabs.findIndex((tab) => sameQuery(tab.query, query));

      stop();

      if (openTabIndex !== -1) {
        changeTab(openTabIndex);
        return false;
      }

      // The new tab starts empty: fill it.
      addTab();
      queryEditor?.setValue(query);
      variableEditor?.setValue(variables ?? '');

      return true;
    },
    [addTab, changeTab, queryEditor, stop, tabs, variableEditor],
  );
}
