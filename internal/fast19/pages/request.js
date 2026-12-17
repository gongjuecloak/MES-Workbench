// Called only by MesPage on a page whose origin and path have already been checked.
async function request(mode, sn, target) {
    switch (mode) {
        case 'card':     return routeCard(sn, '');
        case 'lookup':   return relation(sn, target);
        case 'dispatch': return dispatchStatus(target);
    }
    assert(employee.id && employee.name, '未配置责任人，未扫码');
    switch (mode) {
        case 'mold':    return moldCheck(sn, target);
        case 'report':  return reportCheck(sn, target);
        case 'inspect': return inspectNext(sn, target);
        case 'recv':    return transfer(sn, target, '接收');
        case 'move':    return transfer(sn, target, '移转');
        default: throw Error('不支持的操作，未扫码');
    }
}
