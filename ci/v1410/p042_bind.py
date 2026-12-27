#!/usr/bin/env python3
from lab_api import *
import pathlib
admin,tenant=init()
catalog=api('GET','/api/v1/plugin/catalog',admin)
installation=next(e['installation'] for e in catalog if e['id']=='rct-power-local')
if installation['state']!='enabled':raise RuntimeError('Plugin is not enabled; do not create bindings')
plugin=api('GET','/api/v1/service/plugin/info',tenant,query={'service_identifier':'rct-power-local'})
print('Service plugin info keys',list(plugin) if isinstance(plugin,dict) else type(plugin).__name__)
plugin_id=plugin.get('id') if isinstance(plugin,dict) else None
if not plugin_id:raise RuntimeError('No installed service-plugin ID')
form=api('GET','/api/v1/service/access/voucher/form',tenant,query={'service_plugin_id':plugin_id})
assert 'rct_config' in json.dumps(form), 'actual platform voucher form missing RCT form field'
print('Platform service plugin registry & voucher form OK')
root=pathlib.Path(__file__).resolve().parent
statefile='p042-bound-ids.json'
try: state=read_private(statefile)
except FileNotFoundError: state={}
def persist(task,values):
    state.setdefault(task,{}).update(values);save_private(statefile,state)
profiles={
 'grid':{'grid_power_w':-250,'import_energy_kwh':5.2,'export_energy_kwh':12.5},
 'pv':{'pv_a_power_w':430,'pv_b_power_w':220,'external_pv_power_w':180,'pv_power_w':830,'pv_energy_kwh':24},
 'battery':{'battery_power_w':-75,'soc_pct':62.5,'charged_energy_kwh':3.2,'discharged_energy_kwh':1.2}
}
units={k:('kWh' if k.endswith('_kwh') else '%' if k=='soc_pct' else 'W') for vals in profiles.values() for k in vals}
for task,expected in profiles.items():
    profile_name=task
    mac='rct-lab-'+task
    rcfg={'host':'172.31.219.240','port':8899,'usage':task,'physical_id':mac,'interval_seconds':10,'timeout_seconds':8}
    if task=='pv':rcfg['external_power']=True
    if task=='battery':rcfg.update(primary_capacity_kwh=5,secondary_capacity_kwh=5)
    cfg={'rct_config':json.dumps(rcfg,separators=(',',':'))}
    voucher=json.dumps(cfg,separators=(',',':'))
    persist(task,{'voucher':voucher})  # private runner-only state; never logged/uploaded
    current=state.get(task,{})
    if not current.get('access_id'):
        a=api('POST','/api/v1/service/access',tenant,{'name':'TP819-LAB-'+task,'service_plugin_id':plugin_id,'voucher':voucher},headers={'Idempotency-Key':'tp819-lab-p042-'+task+'-access'})
        persist(task,{'access_id':a['id']});print(task,'Created tenant service access',a['id'])
    current=state[task]
    discovered=api('GET','/api/v1/service/access/device/list',tenant,query={'voucher':voucher,'page':1,'page_size':10})
    records=discovered.get('list',[]) if isinstance(discovered,dict) else []
    assert len(records)==1,(task,'expected one actual discovered device')
    device=records[0]
    assert device.get('device_number') and device.get('protocol_config'),(task,'discovery identity incomplete')
    pc=json.loads(device['protocol_config'])
    assert set(pc)=={'remote_id','device_number'} and pc['remote_id']==mac and pc['device_number']==device['device_number']
    print(task,'Actual platform discovered external ID',device['device_number'],'remote ID',json.loads(device['protocol_config']).get('remote_id'))
    if not current.get('template_id'):
        t=api('POST','/api/v1/device/template',tenant,{'name':'TP819-LAB-'+task+'-'+profile_name,'description':'Read-only lab fixture; no real equipment'})
        if isinstance(t,dict) and t.get('id'):tid=t['id']
        else:
            items=api('GET','/api/v1/device/template',tenant,query={'name':'TP819-LAB-'+task+'-'+profile_name,'page':1,'page_size':10})
            hits=[x for x in items['list'] if x.get('name')=='TP819-LAB-'+task+'-'+profile_name]
            assert len(hits)==1
            tid=hits[0]['id']
        persist(task,{'template_id':tid})
        for key in expected:
            field={'data_identifier':key,'data_name':key,'unit':units[key],'data_type':'Number','read_write_flag':'R','description':''}
            api('POST','/api/v1/device/model/telemetry',tenant,{**field,'device_template_id':tid})
        print(task,'Created actual read-only Thing Model with',len(expected),'fields',tid)
    current=state[task]
    if not current.get('config_id'):
        new=api('POST','/api/v1/device_config',tenant,{'name':'TP819-LAB-'+task+'-config','device_type':'1','protocol_type':'MQTT','device_conn_type':'B','device_template_id':current['template_id']})
        assert isinstance(new,dict) and new.get('id'),'config create did not give ID'
        persist(task,{'config_id':new['id']});print(task,'Created device template/config',new['id'])
    current=state[task]
    if not current.get('device_id'):
        result=api('POST','/api/v1/device/service/access/batch',tenant,{'service_access_id':current['access_id'],'device_list':[{'device_name':'TP819-LAB-'+task,'device_number':device['device_number'],'device_config_id':current['config_id'],'protocol_config':device['protocol_config']}]})
        # API returns device rows; save only IDs, never vouchers.
        if isinstance(result,list) and len(result)==1:d=result[0]
        else:
            rows=api('GET','/api/v1/device/list',tenant,query={'name':'TP819-LAB-'+task,'page':1,'page_size':10})
            hits=[r for r in rows['list'] if r.get('name')=='TP819-LAB-'+task]
            assert len(hits)==1
            d=hits[0]
        assert d.get('id')
        persist(task,{'device_id':d['id'],'device_number':device['device_number'],'expected':expected});print(task,'Actual platform bound device',d['id'])
print('BIND COMPLETE')
