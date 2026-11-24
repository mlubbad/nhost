import { useGraphiQL, useGraphiQLActions } from '@graphiql/react';
import { useEffect, useRef } from 'react';

/**
 * GraphiQL fetches the schema once. Fetches it again with each new transport,
 * so the docs and autocomplete show what the selected role and user can see.
 * Call it inside `GraphiQLProvider`.
 */
export default function useSchemaRefresh() {
  const transport = useGraphiQL((state) => state.transport);
  const { introspect } = useGraphiQLActions();
  const previousTransport = useRef(transport);

  useEffect(() => {
    if (previousTransport.current === transport) {
      return;
    }

    previousTransport.current = transport;
    introspect();
  }, [introspect, transport]);
}
