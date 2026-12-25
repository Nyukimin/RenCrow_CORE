import unittest
from unittest.mock import patch
import collector

class ResourceTests(unittest.TestCase):
    def test_redacts_unknown_fields_and_preserves_real_zero(self):
        obs=collector.project_observation({'cpu_pct':0,'source':'sample','private_key':'not passed','memory':{'name':'RAM','used_bytes':0,'total_bytes':100,'path':'not passed'},'gpus':[{'name':'card0','utilization_pct':101,'serial':'not passed'}]})
        self.assertEqual(obs['cpu_pct'],0)
        self.assertEqual(obs['memory']['used_bytes'],0)
        self.assertIsNone(obs['gpus'][0]['utilization_pct'])
        self.assertNotIn('private_key',obs);self.assertNotIn('path',obs['memory']);self.assertNotIn('serial',obs['gpus'][0])
    def test_config_forbids_command_injection_and_duplicates(self):
        for nodes in ([{'id':'1','kind':'ssh-linux','host':'-oProxyCommand=evil'}],[{'id':'1','kind':'unregistered'},{'id':'1','kind':'local-linux'}]):
            with self.assertRaises(ValueError):collector.validate_config({'nodes':nodes})
    def test_unknown_host_key_never_runs_a_command(self):
        with patch.object(collector,'command',side_effect=AssertionError):
            a=collector.collect_node({'id':'201','kind':'host-key-unconfirmed'})
        self.assertEqual(a['status'],'ホスト鍵確認待ち');self.assertIsNone(a['sampled_at'])
    def test_rate_unit_and_counter_reset(self):
        self.assertEqual(collector.rates({'en0':(5,10),'en1':(9,10)},{'en0':(15,20),'en1':(1,1)},2),[{'name':'en0','rx_bytes_s':5,'tx_bytes_s':5}])
    def test_windows_identity_is_one_to_one_and_unmatched_counters_stay_separate(self):
        # Same size/model deliberately repeated. Never match by order or size alone.
        phys=[{'name':f'Physical {i}','model':'same','total_bytes':100,'kind':'HDD','candidates':hits} for i,hits in enumerate([
            [{'n':1,'m':'unique-id'},{'n':1,'m':'unique-serial-storage'}],
            [{'n':2,'m':'unique-id'},{'n':3,'m':'unique-serial-win32-index'}],
            [{'n':4,'m':'unique-id'}],[{'n':4,'m':'unique-serial-storage'}],[],
        ])]
        os=[{'number':i,'size':100,'canonical_win32':True,'counter_count':1,'read_bytes_s':0,'write_bytes_s':i} for i in range(1,6)]
        x=collector.match_windows_storage({'physical':phys,'os_disks':os,'sampled_at':'2026-01-01T00:00:00Z'})
        self.assertEqual(len([d for d in x['disks'] if d.get('kind')!='I/O counter']),5)
        self.assertEqual(x['disks'][0]['read_bytes_s'],0)
        self.assertEqual(x['disks'][0]['mapping'],'OS Disk 1（一意識別照合）')
        self.assertTrue(all(d['read_bytes_s'] is None for d in x['disks'][1:5]))
        self.assertEqual([d['name'] for d in x['disks'][5:]],['OS Disk 2','OS Disk 3','OS Disk 4','OS Disk 5'])
        self.assertTrue(all('total_bytes' not in d for d in x['disks'][5:]))
    def test_win32_counter_requires_canonical_index_and_unique_counter(self):
        p=[{'name':'Physical 0','total_bytes':100,'candidates':[{'n':1,'m':'unique-id'}]}]
        for canonical,count in ((False,1),(True,2)):
            x=collector.match_windows_storage({'physical':p,'os_disks':[{'number':1,'canonical_win32':canonical,'counter_count':count,'size':100,'read_bytes_s':9}]})
            self.assertTrue(all(d['read_bytes_s'] is None for d in x['disks']))
        self.assertEqual(collector.match_windows_storage({'physical':p,'os_disks':[{'number':1,'canonical_win32':True,'counter_count':1,'size':200,'read_bytes_s':1}]})['disks'][0]['mapping'],'I/O対応未確定')
    def test_external_origin_not_contacted(self):
        with patch('urllib.request.build_opener',side_effect=AssertionError):
            a=collector.read_llm({'name':'not allowed','origin':'http://8.8.8.8:80'})
        self.assertEqual(a['status'],'未取得')

    def test_native_observation_fields_and_unsupported_ranges(self):
        x=collector.project_observation({'source':'fixture','cpu_pct':12,'cpu_model':'CPU','disk_inventory':'partial',
            'gpus':[{'id':'pci-0000:01:00.0','name':'A','memory_kind':'dedicated','fan_pct':0,'serial':'secret'},{'id':'soc-gpu0','name':'B','memory_kind':'shared','fan_pct':101}],
            'fans':[{'id':'hwmon0-fan1','name':'System fan','rpm':0,'source':'hwmon'}],
            'network':[{'name':'eth0','link_speed_bps':1000000000},{'name':'link down','link_speed_bps':0}],
            'rtt_ms':None,'loss_pct':None,'disks':[{'name':'disk','kind':'SSD','total_bytes':100,'used_bytes':None,'available_bytes':None}]})
        self.assertEqual(x['cpu_model'],'CPU');self.assertEqual(x['disk_inventory'],'partial')
        self.assertEqual(x['gpus'][0]['id'],'pci-0000:01:00.0');self.assertEqual(x['gpus'][0]['fan_pct'],0)
        self.assertNotIn('serial',x['gpus'][0]);self.assertIsNone(x['gpus'][1]['fan_pct'])
        self.assertEqual(x['fans'][0]['rpm'],0);self.assertEqual(x['network'][0]['link_speed_bps'],1000000000)
        self.assertIsNone(x['network'][1]['link_speed_bps']);self.assertIsNone(x['disks'][0]['used_bytes'])
    def test_warning_owner_validation(self):
        nodes=[{'id':'201','kind':'unregistered'}]
        valid={'node_id':'201','metric':'disk_temp','device_id':'Physical 0','warn':45,'critical':55}
        c=collector.validate_config({'nodes':nodes,'warnings':[valid]});self.assertEqual(c['warnings'],[valid])
        for w in ({**valid,'metric':'bogus'},{**valid,'node_id':'202'},{**valid,'critical':44},{**valid,'warn':True},{**valid,'critical':float('nan')},{**valid,'command':'bad'}):
            with self.assertRaises(ValueError):collector.validate_config({'nodes':nodes,'warnings':[w]})
        with self.assertRaises(ValueError):collector.validate_config({'nodes':nodes,'warnings':[valid,valid]})
    def test_llm_aggregate_gauge_is_not_request_specific(self):
        class Response:
            def __enter__(self):return self
            def __exit__(self,*_):pass
            def read(self,*_):return b'llamacpp:requests_processing 2\nllamacpp:predicted_tokens_seconds 20\nllamacpp:tokens_predicted_total 500\nllamacpp:tokens_predicted_seconds_total 25\n'
        class Opener:
            def open(self,url,timeout):return Response()
        with patch('urllib.request.build_opener',return_value=Opener()):
            r=collector.read_llm({'name':'model','origin':'http://127.0.0.1:8080'})
        self.assertEqual(r['engine'],'llama.cpp');self.assertEqual(r['request_count'],2)
        self.assertIsNone(r['decode_tps']);self.assertEqual(r['decode_tps_engine'],20)
        self.assertEqual(r['decode_tps_lifetime'],20)

    def test_pci_identity_and_nvidia_fallback_preserve_observations(self):
        self.assertEqual(collector.pci_identity('00000000:01:00.0'),'pci-0000:01:00.0')
        self.assertIsNone(collector.pci_identity('GPU-uuid'))
        with patch.object(collector.shutil,'which',return_value='/usr/bin/nvidia-smi'),patch.object(collector,'command',side_effect=['0, 00000000:01:00.0, card, 0, 1, 2, 42, N/A']):
            row=collector.nvidia()[0]
        self.assertEqual(row['id'],'pci-0000:01:00.0');self.assertEqual(row['utilization_pct'],0);self.assertIsNone(row['fan_pct'])
        with patch.object(collector.shutil,'which',return_value='/usr/bin/nvidia-smi'),patch.object(collector,'command',side_effect=[None,'0, card, 13, 1, 2, 42']):
            row=collector.nvidia()[0]
        self.assertEqual(row['id'],'nvidia-index-0');self.assertEqual(row['utilization_pct'],13)
    def test_same_interface_speed_and_virtual_interface(self):
        import tempfile,pathlib
        with tempfile.TemporaryDirectory() as root:
            root=pathlib.Path(root)
            (root/'en0'/'device').mkdir(parents=True)
            (root/'en0'/'speed').write_text('2500')
            (root/'veth').mkdir()
            (root/'veth'/'speed').write_text('10000')
            rows=collector.link_speed([{'name':'en0'},{'name':'veth'}],root)
        self.assertEqual(rows[0]['link_speed_bps'],2500000000)
        self.assertIsNone(rows[1]['link_speed_bps'])
        out="en0: flags=UP\n media: autoselect (1000baseT <full-duplex>)\n status: active\nen1: flags=UP\n media: autoselect\n status: active\nen7: flags=DOWN\n media: autoselect (1000baseT <full-duplex>)\n status: inactive"
        rows=collector.mac_link_speeds([{'name':'en0'},{'name':'en1'},{'name':'en7'}],out)
        self.assertEqual(rows[0]['link_speed_bps'],1000000000)
        self.assertTrue(all(r['link_speed_bps'] is None for r in rows[1:]))
    def test_linux_fan_zero_is_real_not_absence(self):
        import tempfile,pathlib
        with tempfile.TemporaryDirectory() as root:
            root=pathlib.Path(root);h=root/'hwmon0';h.mkdir()
            (h/'name').write_text('controller')
            (h/'fan1_input').write_text('0');(h/'fan2_input').write_text('N/A')
            rows=collector.linux_fans(root)
        self.assertEqual(len(rows),1);self.assertEqual(rows[0]['rpm'],0)

    def test_model_identity_never_exposes_server_path(self):
        self.assertEqual(collector.observed_model_name({'model_path':'/private/user/example.gguf'}),'example.gguf')
        self.assertIsNone(collector.observed_model_name({'model_path':'/private/user/confidential.txt','model_alias':'/private/token'}))
        self.assertEqual(collector.observed_model_name({'model_alias':'My model v4'}),'My model v4')

if __name__=='__main__':unittest.main()
