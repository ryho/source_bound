// Copy completed snapshot records between explicitly named DynamoDB tables.
// Does not delete source data or migrate orders that could trigger fulfillment.
const {execFileSync}=require('node:child_process');
const assert=require('node:assert/strict');
const [source,destination,region]=process.argv.slice(2);
if(!source||!destination||!region||source===destination)throw new Error('Usage: node scripts/copy-snapshot-metadata.cjs SOURCE_TABLE DESTINATION_TABLE REGION');
const aws=(args)=>JSON.parse(execFileSync('aws',[...args,'--region',region,'--output','json'],{encoding:'utf8',maxBuffer:32*1024*1024}));
const sourceItems=aws(['dynamodb','scan','--table-name',source,'--consistent-read']).Items||[];
const destinationItems=aws(['dynamodb','scan','--table-name',destination,'--consistent-read']).Items||[];
assert.equal(destinationItems.length,0,'Destination must be empty');
for(const item of sourceItems){const record=JSON.parse(item.data.S);assert.equal(record.Kind,'snapshot','Order migration requires separate review');assert(['ready','failed'].includes(record.Status),'Finish active jobs before migration')}
for(const item of sourceItems){execFileSync('aws',['dynamodb','put-item','--table-name',destination,'--item',JSON.stringify(item),'--condition-expression','attribute_not_exists(pk)','--region',region],{encoding:'utf8'})}
const copied=aws(['dynamodb','scan','--table-name',destination,'--consistent-read']).Items||[];
assert.equal(copied.length,sourceItems.length,'Copied record count differs');
for(const item of sourceItems){const match=copied.find(candidate=>candidate.pk.S===item.pk.S);assert.deepEqual(match,item,'Copied record contents differ')}
console.log(`Copied and verified ${copied.length} completed snapshots; source records retained.`);
