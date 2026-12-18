# The import ID is the name of the connectivity association. The key is not
# imported: the next apply replaces the connectivity association unless the
# resource has lifecycle { ignore_changes = [key] }.
terraform import fe_macsec_connectivity_association.uplink uplink-ca
