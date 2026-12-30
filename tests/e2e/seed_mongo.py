import hashlib
import os
import time

from bson.objectid import ObjectId
from pymongo import MongoClient

MONGO_URI = os.environ.get('MONGO_HOST', 'mongodb://mongo:27017/')
GLOBAL_DB_NAME = os.environ.get('DB_NAME', 'cover_letter')

SCORER_JOB_ID = ObjectId('0000000000000000000000dd')

ADMIN_USERNAME = 'e2e-test-user'
_h = hashlib.sha256(ADMIN_USERNAME.encode()).digest()
USER_ID = _h[:16].hex()

# Wait until Mongo is available
end = time.time() + 30
client = None
while time.time() < end:
    try:
        client = MongoClient(MONGO_URI, serverSelectionTimeoutMS=2000)
        client.server_info()
        break
    except Exception:
        time.sleep(0.5)

if not client:
    raise SystemExit('MongoDB not reachable')

# Global collections (job-descriptions, companies, fields) live in DB_NAME
global_db = client[GLOBAL_DB_NAME]
# Per-user collections (identities, job-preference-scores)
# live in <DB_NAME>_<userID>, mirroring the Go API's GetDatabaseName logic
user_db = client[f'{GLOBAL_DB_NAME}_{USER_ID}']

# Clean old data
for c in ['fields', 'companies', 'job-descriptions', 'jobs']:
    try:
        global_db.drop_collection(c)
    except Exception:
        pass
for c in ['identities', 'job-preference-scores']:
    try:
        user_db.drop_collection(c)
    except Exception:
        pass

field = {'field': 'Engineering'}
field_id = global_db['fields'].insert_one(field).inserted_id

company = {'name': 'TestCorp', 'description': 'Testing company', 'field': field_id, 'field_id': field_id}
company_id = global_db['companies'].insert_one(company).inserted_id

identity = {
    'identity': 'id-1',
    'field': field_id,
    'field_id': field_id,
    'name': 'Test Identity',
    'description': 'An identity',
    'preferences': [
        {
            'key': 'remote',
            'guidance': 'Remote',
            'weight': 2.0,
            'enabled': True,
        },
        {
            'key': 'backend',
            'guidance': 'Backend',
            'weight': 1.0,
            'enabled': True,
        },
    ],
}
identity_id = user_db['identities'].insert_one(identity).inserted_id

job_description = {
    '_id': SCORER_JOB_ID,
    'company': company_id,
    'company_id': company_id,
    'title': 'Platform Engineer',
    'description': 'Build backend services and distributed systems for remote teams.',
    'location': 'Remote',
    'platform': 'lever',
    'created_at': {'seconds': 1704067200, 'nanos': 0},
    'updated_at': {'seconds': 1704067200, 'nanos': 0},
}
global_db['job-descriptions'].insert_one(job_description)

print('SEEDED', str(identity_id), str(SCORER_JOB_ID))
