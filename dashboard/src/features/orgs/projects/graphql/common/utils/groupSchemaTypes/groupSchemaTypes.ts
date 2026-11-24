import type { GraphQLNamedType, GraphQLSchema } from 'graphql';

/**
 * Splits a schema's types into tables and everything else, sorted by name.
 * Built in types (`__Type`…) and the root types are left out.
 */
export default function groupSchemaTypes(
  schema: GraphQLSchema | null | undefined,
) {
  if (!schema) {
    return { tables: [], otherTypes: [] };
  }

  const typeMap = schema.getTypeMap();
  const rootTypeNames = new Set(
    [
      schema.getQueryType(),
      schema.getMutationType(),
      schema.getSubscriptionType(),
    ].map((type) => type?.name),
  );
  const types = Object.values(typeMap)
    .filter(
      (type) => !type.name.startsWith('__') && !rootTypeNames.has(type.name),
    )
    .sort((a, b) => a.name.localeCompare(b.name));

  // Every table gets a matching "<table>_aggregate" type.
  const isTable = (type: GraphQLNamedType) =>
    `${type.name}_aggregate` in typeMap;

  return {
    tables: types.filter(isTable),
    otherTypes: types.filter((type) => !isTable(type)),
  };
}
